package controller

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stripe/stripe-go/v81"
	"gorm.io/gorm"
)

// fakeStripeCheckout answers Checkout Session creation like Stripe does and
// keeps the form of every session it was asked to create.
type fakeStripeCheckout struct {
	mu    sync.Mutex
	forms []url.Values
}

func (f *fakeStripeCheckout) lastForm(t *testing.T) url.Values {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	require.NotEmpty(t, f.forms, "no Checkout Session was created")
	return f.forms[len(f.forms)-1]
}

func useFakeStripeCheckout(t *testing.T) *fakeStripeCheckout {
	t.Helper()
	fake := &fakeStripeCheckout{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/checkout/sessions" {
			http.NotFound(w, r)
			return
		}
		require.NoError(t, r.ParseForm())
		fake.mu.Lock()
		fake.forms = append(fake.forms, r.PostForm)
		id := fmt.Sprintf("cs_test_%d", len(fake.forms))
		fake.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":     id,
			"object": "checkout.session",
			"url":    "https://checkout.stripe.test/" + id,
		})
	}))
	t.Cleanup(server.Close)

	stripe.SetBackend(stripe.APIBackend, stripe.GetBackendWithConfig(stripe.APIBackend, &stripe.BackendConfig{
		URL:               stripe.String(server.URL),
		HTTPClient:        server.Client(),
		MaxNetworkRetries: stripe.Int64(0),
		LeveledLogger:     &stripe.LeveledLogger{Level: stripe.LevelNull},
	}))
	t.Cleanup(func() { stripe.SetBackend(stripe.APIBackend, nil) })

	originalAPISecret := setting.StripeApiSecret
	originalWebhookSecret := setting.StripeWebhookSecret
	originalServerAddress := system_setting.ServerAddress
	t.Cleanup(func() {
		setting.StripeApiSecret = originalAPISecret
		setting.StripeWebhookSecret = originalWebhookSecret
		system_setting.ServerAddress = originalServerAddress
	})
	setting.StripeApiSecret = "sk_test_checkout"
	setting.StripeWebhookSecret = "whsec_test_checkout"
	system_setting.ServerAddress = "https://dashboard.example.com/"
	return fake
}

func openStripeCheckoutTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	gin.SetMode(gin.TestMode)
	originalDB, originalLogDB := model.DB, model.LOG_DB
	originalRedis := common.RedisEnabled
	originalMain, originalLog := common.MainDatabaseType(), common.LogDatabaseType()
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.SubscriptionPlan{}, &model.SubscriptionOrder{}, &model.TopUp{}))
	model.DB, model.LOG_DB = db, db
	common.RedisEnabled = false
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		model.DB, model.LOG_DB = originalDB, originalLogDB
		common.RedisEnabled = originalRedis
		common.SetDatabaseTypes(originalMain, originalLog)
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func TestStripeSubscriptionCheckoutReturnsToTheBillingPage(t *testing.T) {
	confirmPaymentComplianceForTest(t)
	fake := useFakeStripeCheckout(t)
	db := openStripeCheckoutTestDB(t)

	user := model.User{Username: "stripe_buyer", Password: "password123", Email: "buyer@example.com", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&user).Error)
	plan := model.SubscriptionPlan{
		Title:         "Monthly",
		PriceAmount:   9.5,
		DurationUnit:  model.SubscriptionDurationMonth,
		DurationValue: 1,
		Enabled:       true,
		StripePriceId: "price_monthly",
	}
	require.NoError(t, db.Create(&plan).Error)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/subscription/stripe/pay", strings.NewReader(fmt.Sprintf(`{"plan_id":%d}`, plan.Id)))
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Set("id", user.Id)
	SubscriptionRequestStripePay(ctx)

	require.Equal(t, http.StatusOK, recorder.Code)
	var response struct {
		Message string `json:"message"`
		Data    struct {
			PayLink string `json:"pay_link"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response), recorder.Body.String())
	require.Equal(t, "success", response.Message, recorder.Body.String())
	assert.Equal(t, "https://checkout.stripe.test/cs_test_1", response.Data.PayLink)

	form := fake.lastForm(t)
	assert.Equal(t, "https://dashboard.example.com/billing", form.Get("success_url"))
	assert.Equal(t, "https://dashboard.example.com/billing", form.Get("cancel_url"))
	assert.Equal(t, "subscription", form.Get("mode"))
	assert.Equal(t, "price_monthly", form.Get("line_items[0][price]"))

	var order model.SubscriptionOrder
	require.NoError(t, db.Where("user_id = ? AND plan_id = ?", user.Id, plan.Id).First(&order).Error)
	assert.Equal(t, stripeTradeNo("cs_test_1"), order.TradeNo)
}

func TestStripeTopUpCheckoutCancelsToTheBillingPage(t *testing.T) {
	fake := useFakeStripeCheckout(t)
	originalPriceID := setting.StripePriceId
	t.Cleanup(func() { setting.StripePriceId = originalPriceID })
	setting.StripePriceId = "price_topup"

	checkout, err := createStripeTopUpSession("", "buyer@example.com", 3, "", "")
	require.NoError(t, err)
	assert.Equal(t, "https://checkout.stripe.test/cs_test_1", checkout.URL)

	form := fake.lastForm(t)
	assert.Equal(t, "https://dashboard.example.com/usage-logs", form.Get("success_url"))
	assert.Equal(t, "https://dashboard.example.com/billing", form.Get("cancel_url"))
}

// With a subscription group order, no payment method sells a plan whose group
// ranks below the buyer's: the answer names both groups as the pricing page
// names them in the buyer's language, and nothing is ordered or charged. Any
// other plan, and every plan without an order, is sold as before.
func TestPlanBelowBuyersGroupIsNotSold(t *testing.T) {
	const refusal = "Your account is in the {{current}} group, which already includes {{target}}. This plan cannot be bought while that lasts."
	confirmPaymentComplianceForTest(t)
	useFakeStripeCheckout(t)
	initModelListColumnNames(t)
	db := openStripeCheckoutTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.UserSubscription{}, &model.Log{}))
	// A plan read by another test may be cached under the id of one of these.
	require.NoError(t, model.PurgeSubscriptionPlanCache())
	t.Cleanup(func() { assert.NoError(t, model.PurgeSubscriptionPlanCache()) })
	originalGeneral := *operation_setting.GetGeneralSetting()
	originalPayment := *operation_setting.GetPaymentSetting()
	t.Cleanup(func() {
		*operation_setting.GetGeneralSetting() = originalGeneral
		*operation_setting.GetPaymentSetting() = originalPayment
	})
	require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("general_setting"), map[string]string{
		"pricing_group_labels": `{"high":{"en":"Professional","fr":"Professionnel"},"mid":{"en":"Economy"}}`,
	}))
	setOrder := func(t *testing.T, order string) {
		require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("payment_setting"), map[string]string{
			"subscription_group_order": order,
		}))
	}

	plans := map[string]*model.SubscriptionPlan{}
	for _, group := range []string{"low", "mid", "high"} {
		plans[group] = &model.SubscriptionPlan{Title: "Plan of " + group, PriceAmount: 10, DurationUnit: model.SubscriptionDurationMonth,
			DurationValue: 1, Enabled: true, UpgradeGroup: group, StripePriceId: "price_" + group}
		require.NoError(t, db.Create(plans[group]).Error)
	}
	buyers := 0
	newBuyer := func(t *testing.T, group string) *model.User {
		buyers++
		user := &model.User{Username: fmt.Sprintf("buyer_%d", buyers), Password: "password123", Status: common.UserStatusEnabled,
			Group: group, Quota: 50000000, AffCode: fmt.Sprintf("buyer%d", buyers)}
		user.SetSetting(dto.UserSetting{Language: "fr"})
		require.NoError(t, db.Create(user).Error)
		return user
	}
	type answer struct {
		Success       *bool          `json:"success"`
		Message       string         `json:"message"`
		MessageKey    string         `json:"message_key"`
		MessageParams map[string]any `json:"message_params"`
	}
	buy := func(t *testing.T, handler gin.HandlerFunc, user *model.User, plan *model.SubscriptionPlan) answer {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodPost, "/api/subscription/pay",
			strings.NewReader(fmt.Sprintf(`{"plan_id":%d,"payment_method":"bank"}`, plan.Id)))
		ctx.Request.Header.Set("Content-Type", "application/json")
		ctx.Set("id", user.Id)
		handler(ctx)
		var result answer
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result), recorder.Body.String())
		return result
	}
	after := func(t *testing.T, user *model.User) (group string, quota int, orders, subscriptions int64) {
		var saved model.User
		require.NoError(t, db.First(&saved, user.Id).Error)
		require.NoError(t, db.Model(&model.SubscriptionOrder{}).Where("user_id = ?", user.Id).Count(&orders).Error)
		require.NoError(t, db.Model(&model.UserSubscription{}).Where("user_id = ?", user.Id).Count(&subscriptions).Error)
		return saved.Group, saved.Quota, orders, subscriptions
	}

	setOrder(t, `["low","mid","high"]`)
	for name, handler := range map[string]gin.HandlerFunc{
		"balance":       SubscriptionRequestBalancePay,
		"epay":          SubscriptionRequestEpay,
		"stripe":        SubscriptionRequestStripePay,
		"creem":         SubscriptionRequestCreemPay,
		"waffo pancake": SubscriptionRequestWaffoPancakePay,
	} {
		t.Run("refused by "+name, func(t *testing.T) {
			user := newBuyer(t, "high")
			result := buy(t, handler, user, plans["mid"])
			assert.Equal(t, refusal, result.MessageKey)
			assert.Equal(t, map[string]any{"current": "Professionnel", "target": "Economy"}, result.MessageParams)
			assert.Equal(t, "Your account is in the Professionnel group, which already includes Economy. This plan cannot be bought while that lasts.", result.Message)
			require.NotNil(t, result.Success)
			assert.False(t, *result.Success)
			group, quota, orders, subscriptions := after(t, user)
			assert.Equal(t, "high", group)
			assert.Equal(t, 50000000, quota)
			assert.Zero(t, orders)
			assert.Zero(t, subscriptions)
		})
	}
	t.Run("a group without a display name is named by its key", func(t *testing.T) {
		result := buy(t, SubscriptionRequestBalancePay, newBuyer(t, "mid"), plans["low"])
		assert.Equal(t, refusal, result.MessageKey)
		assert.Equal(t, map[string]any{"current": "Economy", "target": "low"}, result.MessageParams)
	})

	sold := []struct {
		name      string
		order     string
		group     string
		planGroup string
	}{
		{"a plan of a higher group, from the lowest", `["low","mid","high"]`, "low", "high"},
		{"a plan of a higher group, from the middle", `["low","mid","high"]`, "mid", "high"},
		{"a plan of the next group", `["low","mid","high"]`, "low", "mid"},
		{"a plan of the buyer's own group", `["low","mid","high"]`, "mid", "mid"},
		{"a buyer whose group the order does not name", `["low","mid","high"]`, "partner", "mid"},
		{"a plan of a lower group without an order", `[]`, "high", "mid"},
	}
	for _, tc := range sold {
		t.Run("sold from the balance: "+tc.name, func(t *testing.T) {
			setOrder(t, tc.order)
			user := newBuyer(t, tc.group)
			result := buy(t, SubscriptionRequestBalancePay, user, plans[tc.planGroup])
			require.NotNil(t, result.Success)
			assert.True(t, *result.Success, result.Message)
			group, quota, orders, subscriptions := after(t, user)
			assert.Equal(t, tc.planGroup, group)
			assert.Equal(t, 45000000, quota)
			assert.EqualValues(t, 1, orders)
			assert.EqualValues(t, 1, subscriptions)
		})
	}
	t.Run("sold through a payment provider: a plan of a higher group", func(t *testing.T) {
		setOrder(t, `["low","mid","high"]`)
		user := newBuyer(t, "mid")
		result := buy(t, SubscriptionRequestStripePay, user, plans["high"])
		assert.Equal(t, "success", result.Message)
		_, _, orders, _ := after(t, user)
		assert.EqualValues(t, 1, orders)
	})
}

func TestPlanWithNoEndDateIsSavedOnlyWithUnitsAndNoRefill(t *testing.T) {
	const (
		needsUnits = "A plan with no time limit needs a total quota above 0: it ends when that quota is used up"
		noRefill   = "A plan with no time limit cannot reset its quota: it ends when that quota is used up"
	)
	confirmPaymentComplianceForTest(t)
	initModelListColumnNames(t)
	db := openStripeCheckoutTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.UserSubscription{}, &model.Log{}))
	require.NoError(t, model.PurgeSubscriptionPlanCache())
	t.Cleanup(func() { assert.NoError(t, model.PurgeSubscriptionPlanCache()) })

	type answer struct {
		Success    bool            `json:"success"`
		MessageKey string          `json:"message_key"`
		Data       json.RawMessage `json:"data"`
	}
	call := func(t *testing.T, handler gin.HandlerFunc, method string, body string, prepare func(*gin.Context)) answer {
		t.Helper()
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(method, "/api/subscription", strings.NewReader(body))
		ctx.Request.Header.Set("Content-Type", "application/json")
		if prepare != nil {
			prepare(ctx)
		}
		handler(ctx)
		var result answer
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result), recorder.Body.String())
		return result
	}
	// The plan is written as the console sends it: the unit by its name.
	planBody := func(unit string, total int, reset string) string {
		return fmt.Sprintf(`{"plan":{"title":"Units","price_amount":10,"duration_unit":%q,"duration_value":1,"enabled":true,"total_amount":%d,"quota_reset_period":%q}}`,
			unit, total, reset)
	}
	update := func(t *testing.T, id int, body string) answer {
		return call(t, AdminUpdateSubscriptionPlan, http.MethodPut, body, func(ctx *gin.Context) {
			ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(id)}}
		})
	}
	savedPlans := func(t *testing.T) []model.SubscriptionPlan {
		t.Helper()
		var plans []model.SubscriptionPlan
		require.NoError(t, db.Order("id").Find(&plans).Error)
		return plans
	}

	t.Run("a new plan without units is refused", func(t *testing.T) {
		result := call(t, AdminCreateSubscriptionPlan, http.MethodPost, planBody("none", 0, "never"), nil)
		assert.False(t, result.Success)
		assert.Equal(t, needsUnits, result.MessageKey)
		assert.Empty(t, savedPlans(t))
	})
	t.Run("a new plan that refills its units is refused", func(t *testing.T) {
		result := call(t, AdminCreateSubscriptionPlan, http.MethodPost, planBody("none", 500, "monthly"), nil)
		assert.False(t, result.Success)
		assert.Equal(t, noRefill, result.MessageKey)
		assert.Empty(t, savedPlans(t))
	})

	monthly := &model.SubscriptionPlan{Title: "Monthly", PriceAmount: 10, DurationUnit: model.SubscriptionDurationMonth,
		DurationValue: 1, Enabled: true, QuotaResetPeriod: model.SubscriptionResetNever}
	require.NoError(t, db.Create(monthly).Error)
	t.Run("a plan changed to no end date without units is refused", func(t *testing.T) {
		result := update(t, monthly.Id, planBody("none", 0, "never"))
		assert.False(t, result.Success)
		assert.Equal(t, needsUnits, result.MessageKey)
		assert.Equal(t, model.SubscriptionDurationMonth, savedPlans(t)[0].DurationUnit)
	})
	t.Run("a plan changed to no end date with a refill is refused", func(t *testing.T) {
		result := update(t, monthly.Id, planBody("none", 500, "daily"))
		assert.False(t, result.Success)
		assert.Equal(t, noRefill, result.MessageKey)
		assert.Equal(t, model.SubscriptionDurationMonth, savedPlans(t)[0].DurationUnit)
	})

	t.Run("with units and no refill the plan is saved, changed and read back", func(t *testing.T) {
		result := call(t, AdminCreateSubscriptionPlan, http.MethodPost, planBody("none", 500, "never"), nil)
		require.True(t, result.Success, result.MessageKey)
		plans := savedPlans(t)
		require.Len(t, plans, 2)
		assert.Equal(t, "none", plans[1].DurationUnit)
		assert.EqualValues(t, 500, plans[1].TotalAmount)

		require.True(t, update(t, plans[1].Id, planBody("none", 800, "never")).Success)
		assert.EqualValues(t, 800, savedPlans(t)[1].TotalAmount)
		assert.Equal(t, "none", savedPlans(t)[1].DurationUnit)
	})

	t.Run("the plan and its subscription tell a client there is no end", func(t *testing.T) {
		plan := savedPlans(t)[1]
		buyer := &model.User{Username: "buyer_no_end", Password: "password123", Status: common.UserStatusEnabled,
			Group: "default", Quota: 50000000, AffCode: "buyernoend"}
		require.NoError(t, db.Create(buyer).Error)
		asBuyer := func(ctx *gin.Context) {
			ctx.Set("id", buyer.Id)
			ctx.Set("group", buyer.Group)
		}

		listed := call(t, GetSubscriptionPlans, http.MethodGet, "", asBuyer)
		var offered []struct {
			Plan struct {
				Id           int    `json:"id"`
				DurationUnit string `json:"duration_unit"`
			} `json:"plan"`
		}
		require.NoError(t, common.Unmarshal(listed.Data, &offered))
		units := map[int]string{}
		for _, row := range offered {
			units[row.Plan.Id] = row.Plan.DurationUnit
		}
		assert.Equal(t, map[int]string{monthly.Id: model.SubscriptionDurationMonth, plan.Id: "none"}, units)

		bought := call(t, SubscriptionRequestBalancePay, http.MethodPost, fmt.Sprintf(`{"plan_id":%d}`, plan.Id), asBuyer)
		require.True(t, bought.Success, bought.MessageKey)

		// A date would be a positive end_time: the field is sent, and is 0.
		type row struct {
			Subscription map[string]any `json:"subscription"`
		}
		var own struct {
			Subscriptions    []row `json:"subscriptions"`
			AllSubscriptions []row `json:"all_subscriptions"`
		}
		require.NoError(t, common.Unmarshal(call(t, GetSubscriptionSelf, http.MethodGet, "", asBuyer).Data, &own))
		var forAdmin []row
		require.NoError(t, common.Unmarshal(call(t, AdminListUserSubscriptions, http.MethodGet, "", func(ctx *gin.Context) {
			ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(buyer.Id)}}
		}).Data, &forAdmin))
		for name, rows := range map[string][]row{"active": own.Subscriptions, "all": own.AllSubscriptions, "admin": forAdmin} {
			require.Len(t, rows, 1, name)
			subscription := rows[0].Subscription
			assert.Equal(t, "active", subscription["status"], name)
			assert.EqualValues(t, 0, subscription["end_time"], name)
			assert.EqualValues(t, 0, subscription["next_reset_time"], name)
			assert.EqualValues(t, 800, subscription["amount_total"], name)
		}
	})
}
