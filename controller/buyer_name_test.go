package controller

import (
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Calcium-Ion/go-epay/epay"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A buyer's first and last name are kept in the account's settings; saving
// them changes nothing else there.
func TestUpdateSelfSavesBuyerName(t *testing.T) {
	user, identity := setupSecurityEnrollmentTest(t)
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", user.Id).Update("setting", displayCurrencyTestSetting).Error)
	before := storedUserSetting(t, user.Id)

	response := securityEnrollmentRequest(http.MethodPut, "/api/user/self", `{"first_name":"  Ada ","last_name":"Lovelace\t"}`, "", identity, UpdateSelf)

	var result securityEnrollmentResponse
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	after := storedUserSetting(t, user.Id)
	assert.Equal(t, "Ada", after["first_name"])
	assert.Equal(t, "Lovelace", after["last_name"])
	delete(after, "first_name")
	delete(after, "last_name")
	assert.Equal(t, before, after)
}

// The joiners some scripts write names with are kept.
func TestUpdateSelfKeepsJoinersInBuyerName(t *testing.T) {
	user, identity := setupSecurityEnrollmentTest(t)

	response := securityEnrollmentRequest(http.MethodPut, "/api/user/self", `{"first_name":"\u0639\u0644\u06cc\u200c\u0631\u0636\u0627","last_name":"O'Neil-Smith"}`, "", identity, UpdateSelf)

	var result securityEnrollmentResponse
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	after := storedUserSetting(t, user.Id)
	assert.Equal(t, "\u0639\u0644\u06cc\u200c\u0631\u0636\u0627", after["first_name"])
	assert.Equal(t, "O'Neil-Smith", after["last_name"])
}

func TestUpdateSelfRefusesIncompleteBuyerName(t *testing.T) {
	long := strings.Repeat("a", 51)
	for name, body := range map[string]string{
		"empty first name":            `{"first_name":"","last_name":"Lovelace"}`,
		"blank last name":             `{"first_name":"Ada","last_name":"   "}`,
		"first name alone":            `{"first_name":"Ada"}`,
		"last name alone":             `{"last_name":"Lovelace"}`,
		"a number":                    `{"first_name":1,"last_name":"Lovelace"}`,
		"null":                        `{"first_name":null,"last_name":"Lovelace"}`,
		"over fifty characters":       `{"first_name":"` + long + `","last_name":"Lovelace"}`,
		"a line break in the name":    `{"first_name":"Ada\nB","last_name":"Lovelace"}`,
		"only an invisible character": `{"first_name":"\u200b","last_name":"Lovelace"}`,
		"a direction override":        `{"first_name":"Ada\u202e","last_name":"Lovelace"}`,
		"no letter":                   `{"first_name":"Ada","last_name":"--"}`,
	} {
		t.Run(name, func(t *testing.T) {
			user, identity := setupSecurityEnrollmentTest(t)
			require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", user.Id).Update("setting", displayCurrencyTestSetting).Error)
			before := storedUserSetting(t, user.Id)

			response := securityEnrollmentRequest(http.MethodPut, "/api/user/self", body, "", identity, UpdateSelf)

			var result securityEnrollmentResponse
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.False(t, result.Success, response.Body.String())
			assert.Equal(t, "First and last name must each be 1 to 50 characters", result.MessageKey)
			assert.Equal(t, before, storedUserSetting(t, user.Id))
		})
	}
}

type buyerNameOrderResponse struct {
	Message    string `json:"message"`
	MessageKey string `json:"message_key"`
	Success    *bool  `json:"success"`
	Data       any    `json:"data"`
	URL        string `json:"url"`
}

// setupBuyerNameOrders prepares an Epay merchant, one payment method and one
// plan, and returns a function that asks for a top-up or a plan order.
func setupBuyerNameOrders(t *testing.T, required bool) (*model.User, func(t *testing.T, plan bool) buyerNameOrderResponse) {
	t.Helper()
	user, identity := setupSecurityEnrollmentTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TopUp{}, &model.SubscriptionPlan{}, &model.SubscriptionOrder{}, &model.UserSubscription{}))
	// Sets the quoted column names the user-group lookup reads with.
	require.NoError(t, model.InitLogDB())

	payment := operation_setting.GetPaymentSetting()
	originalPayment := *payment
	originalMethods, originalAddress := operation_setting.PayMethods, operation_setting.PayAddress
	originalID, originalKey := operation_setting.EpayId, operation_setting.EpayKey
	t.Cleanup(func() {
		*payment = originalPayment
		operation_setting.PayMethods, operation_setting.PayAddress = originalMethods, originalAddress
		operation_setting.EpayId, operation_setting.EpayKey = originalID, originalKey
	})
	payment.ComplianceConfirmed = true
	payment.ComplianceTermsVersion = operation_setting.CurrentComplianceTermsVersion
	payment.EpaySignType = operation_setting.EpaySignTypeMD5
	payment.BuyerNameRequired = required
	operation_setting.PayMethods = []map[string]string{{"name": "Bank", "type": "bank"}}
	operation_setting.PayAddress = "https://pay.example.com"
	operation_setting.EpayId, operation_setting.EpayKey = "1001", "merchant-key"

	plan := model.SubscriptionPlan{Title: "Monthly", PriceAmount: 10, Enabled: true, DurationUnit: "month", DurationValue: 1}
	require.NoError(t, model.DB.Create(&plan).Error)

	return user, func(t *testing.T, forPlan bool) buyerNameOrderResponse {
		t.Helper()
		var response *httptest.ResponseRecorder
		if forPlan {
			response = securityEnrollmentRequest(http.MethodPost, "/api/subscription/epay/pay", `{"plan_id":1,"payment_method":"bank"}`, "", identity, SubscriptionRequestEpay)
		} else {
			response = securityEnrollmentRequest(http.MethodPost, "/api/user/pay", `{"amount":10,"payment_method":"bank"}`, "", identity, RequestEpay)
		}
		var result buyerNameOrderResponse
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result), response.Body.String())
		return result
	}
}

func buyerNameOrderCount(t *testing.T) int64 {
	t.Helper()
	var topUps, planOrders int64
	// A plan order also has a row in the order history: it is one order.
	planTradeNos := model.DB.Model(&model.SubscriptionOrder{}).Select("trade_no")
	require.NoError(t, model.DB.Model(&model.TopUp{}).Where("trade_no NOT IN (?)", planTradeNos).Count(&topUps).Error)
	require.NoError(t, model.DB.Model(&model.SubscriptionOrder{}).Count(&planOrders).Error)
	return topUps + planOrders
}

func saveBuyerName(t *testing.T, user *model.User, setting string) {
	t.Helper()
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", user.Id).Update("setting", setting).Error)
}

// With the option on, an Epay order tells the payment provider who buys, in
// Epay's own optional field `param`, inside the signature; without a name no
// order is made. With the option off the request is the one it was.
func TestEpayOrdersCarryBuyerName(t *testing.T) {
	kinds := map[string]bool{"top-up": false, "plan": true}

	for kind, forPlan := range kinds {
		t.Run(kind+": option off, no buyer field", func(t *testing.T) {
			user, order := setupBuyerNameOrders(t, false)
			saveBuyerName(t, user, `{"first_name":"Ada","last_name":"Lovelace"}`)

			result := order(t, forPlan)

			require.Equal(t, "success", result.Message)
			assert.NotContains(t, result.Data, "param")
		})

		t.Run(kind+": option on without a name, refused and no order made", func(t *testing.T) {
			_, order := setupBuyerNameOrders(t, true)

			result := order(t, forPlan)

			assert.NotEqual(t, "success", result.Message)
			assert.Equal(t, "Enter your first and last name before paying", result.MessageKey)
			assert.Zero(t, buyerNameOrderCount(t))
		})

		t.Run(kind+": option on with a name, signed buyer field", func(t *testing.T) {
			user, order := setupBuyerNameOrders(t, true)
			saveBuyerName(t, user, `{"first_name":"Ada","last_name":"Lovelace"}`)

			result := order(t, forPlan)

			require.Equal(t, "success", result.Message)
			params := map[string]string{}
			for key, value := range result.Data.(map[string]any) {
				params[key] = value.(string)
			}
			assert.JSONEq(t, `{"buyer":"Ada Lovelace"}`, params["param"])
			expected, err := epay.GenerateParamsWithError(maps.Clone(params), "merchant-key")
			require.NoError(t, err)
			assert.Equal(t, expected["sign"], params["sign"], "the signature covers the buyer field")
			assert.EqualValues(t, 1, buyerNameOrderCount(t))
		})
	}
}

// A name with the characters a signature or a form would trip over still
// reaches the provider whole: Epay refuses a value that holds an ampersand.
func TestEpayOrderCarriesAnyBuyerNameSigned(t *testing.T) {
	user, order := setupBuyerNameOrders(t, true)
	saveBuyerName(t, user, `{"first_name":"A&B \"C\"","last_name":"<D>=E"}`)

	result := order(t, false)

	require.Equal(t, "success", result.Message, "%v", result.Data)
	params := map[string]string{}
	for key, value := range result.Data.(map[string]any) {
		params[key] = value.(string)
	}
	assert.NotContains(t, params["param"], "&")
	var sent map[string]string
	require.NoError(t, common.Unmarshal([]byte(params["param"]), &sent))
	assert.Equal(t, map[string]string{"buyer": `A&B "C" <D>=E`}, sent)
	expected, err := epay.GenerateParamsWithError(maps.Clone(params), "merchant-key")
	require.NoError(t, err)
	assert.Equal(t, expected["sign"], params["sign"])
}

// The console learns from /api/status whether to ask for the buyer's name.
func TestBuyerNameRequiredInStatus(t *testing.T) {
	payment := operation_setting.GetPaymentSetting()
	original := *payment
	originalOptionMap := common.OptionMap
	t.Cleanup(func() {
		*payment = original
		common.OptionMap = originalOptionMap
	})
	common.OptionMap = map[string]string{}

	for _, required := range []bool{false, true} {
		payment.BuyerNameRequired = required
		response := httptest.NewRecorder()
		context, _ := gin.CreateTestContext(response)
		context.Request = httptest.NewRequest(http.MethodGet, "/api/status", nil)

		GetStatus(context)

		var payload struct {
			Data map[string]any `json:"data"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
		assert.Equal(t, required, payload.Data["buyer_name_required"])
	}
}
