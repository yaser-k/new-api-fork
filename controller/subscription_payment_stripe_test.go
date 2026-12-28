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
	"github.com/QuantumNous/new-api/setting"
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
