package controller

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	orderPaymentLookupURLOption = "payment_setting.order_payment_lookup_url"
	orderHistoryDaysOption      = "payment_setting.order_history_days"
)

type orderHistoryTestPage struct {
	Success bool `json:"success"`
	Data    struct {
		Total               int              `json:"total"`
		Items               []map[string]any `json:"items"`
		PaymentsUnavailable *bool            `json:"payments_unavailable"`
	} `json:"data"`
}

func (page orderHistoryTestPage) item(t *testing.T, tradeNo string) map[string]any {
	t.Helper()
	for _, item := range page.Data.Items {
		if item["trade_no"] == tradeNo {
			return item
		}
	}
	require.Failf(t, "order not listed", "%s", tradeNo)
	return nil
}

func (page orderHistoryTestPage) payment(t *testing.T, tradeNo string) map[string]any {
	t.Helper()
	payment, found := page.item(t, tradeNo)["payment"].(map[string]any)
	require.True(t, found, "%s has no payment", tradeNo)
	return payment
}

func orderHistoryTestRequest(t *testing.T, identity service.AuthIdentity, path string, handler gin.HandlerFunc) orderHistoryTestPage {
	t.Helper()
	response := securityEnrollmentRequest(http.MethodGet, path, "", "", identity, handler)
	var page orderHistoryTestPage
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &page), response.Body.String())
	require.True(t, page.Success, response.Body.String())
	return page
}

// setupOrderHistory stores one buyer's orders of several kinds and another
// buyer's order, with an Epay merchant set up.
func setupOrderHistory(t *testing.T) service.AuthIdentity {
	t.Helper()
	user, identity := setupSecurityEnrollmentTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TopUp{}, &model.SubscriptionPlan{}, &model.SubscriptionOrder{}, &model.UserSubscription{}))

	payment := operation_setting.GetPaymentSetting()
	originalPayment, originalOptions := *payment, common.OptionMap
	originalID, originalKey, originalMethods := operation_setting.EpayId, operation_setting.EpayKey, operation_setting.PayMethods
	common.OptionMap = map[string]string{}
	t.Cleanup(func() {
		*payment, common.OptionMap = originalPayment, originalOptions
		operation_setting.EpayId, operation_setting.EpayKey, operation_setting.PayMethods = originalID, originalKey, originalMethods
	})
	operation_setting.PayMethods = []map[string]string{{"name": "Online payment", "type": "bank"}}
	operation_setting.EpayId, operation_setting.EpayKey = "1001", "merchant-key"

	now := common.GetTimestamp()
	pack := func(owner int, tradeNo, provider, status string) {
		require.NoError(t, model.DB.Create(&model.TopUp{UserId: owner, Amount: 10, Money: 73, TradeNo: tradeNo,
			PaymentMethod: "bank", PaymentProvider: provider, Status: status, CreateTime: now}).Error)
	}
	pack(user.Id, "pack-paid", model.PaymentProviderEpay, common.TopUpStatusSuccess)
	pack(user.Id, "pack-failed", model.PaymentProviderEpay, common.TopUpStatusPending)
	pack(user.Id, "pack-abandoned", model.PaymentProviderEpay, common.TopUpStatusPending)
	pack(user.Id, "pack-before-records", model.PaymentProviderEpay, common.TopUpStatusSuccess)
	pack(user.Id, "pack-stripe", model.PaymentProviderStripe, common.TopUpStatusPending)
	pack(user.Id+1, "pack-of-another-buyer", model.PaymentProviderEpay, common.TopUpStatusSuccess)

	plan := model.SubscriptionPlan{Title: "Monthly 25M", PriceAmount: 10, Enabled: true, DurationUnit: "month", DurationValue: 1}
	require.NoError(t, model.DB.Create(&plan).Error)
	for tradeNo, provider := range map[string]string{"plan-paid": model.PaymentProviderEpay, "plan-stripe": model.PaymentProviderStripe} {
		order := model.SubscriptionOrder{UserId: user.Id, PlanId: plan.Id, Money: 10, TradeNo: tradeNo,
			PaymentMethod: "bank", PaymentProvider: provider, Status: common.TopUpStatusPending}
		require.NoError(t, order.Insert())
	}
	return identity
}

type orderPaymentTestQuestion struct {
	PID    string   `json:"pid"`
	Time   int64    `json:"time"`
	Orders []string `json:"orders"`
}

// startOrderPaymentRecords is a payment provider that answers every signed
// question with the same records, asked for or not, and keeps the questions.
func startOrderPaymentRecords(t *testing.T, records string) *[]orderPaymentTestQuestion {
	t.Helper()
	var questions []orderPaymentTestQuestion
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mac := hmac.New(sha256.New, []byte("merchant-key"))
		mac.Write(body)
		var question orderPaymentTestQuestion
		if r.Method != http.MethodPost || r.URL.Path != "/order-payments" ||
			r.Header.Get("X-Signature") != hex.EncodeToString(mac.Sum(nil)) ||
			common.Unmarshal(body, &question) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		questions = append(questions, question)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"orders":`+records+`}`)
	}))
	t.Cleanup(server.Close)
	require.NoError(t, model.UpdateOption(orderPaymentLookupURLOption, server.URL+"/order-payments"))
	return &questions
}

const orderPaymentTestRecords = `{
	"pack-paid": {"state":"paid","provider":{"fa":"\u0628\u0627\u0646\u06a9","en":"First Bank"},"reference":"240011223344","card":"6104-33**-****-1234","paid_at":1700000100,"price":1000,"tax":100,"total":1100,"tax_percent":10,"receipt_url":"https://pay.example.com/receipt?token=abc"},
	"pack-failed": {"state":"failed","provider":{"en":"First Bank"},"price":1000,"tax":100,"total":1100,"tax_percent":10,"result":{"fa":"\u0644\u063a\u0648"},"code":"17","receipt_url":"javascript:alert(1)"},
	"plan-paid": {"state":"processing","provider":{"en":"First Bank"},"price":2000,"tax":200,"total":2200,"tax_percent":10},
	"pack-stripe": {"state":"paid","total":1},
	"pack-of-another-buyer": {"state":"paid","reference":"999","total":5}
}`

// A buyer sees, on each of their own orders the Epay provider handles, what
// the provider has on record about its payment.
func TestOrderHistoryShowsTheBuyersOwnPayments(t *testing.T) {
	identity := setupOrderHistory(t)
	questions := startOrderPaymentRecords(t, orderPaymentTestRecords)

	page := orderHistoryTestRequest(t, identity, "/api/user/topup/self?p=1&page_size=20", GetUserTopUps)

	require.Len(t, *questions, 1)
	assert.Equal(t, "1001", (*questions)[0].PID)
	assert.InDelta(t, common.GetTimestamp(), (*questions)[0].Time, 5)
	assert.ElementsMatch(t, []string{"pack-paid", "pack-failed", "pack-abandoned", "pack-before-records", "plan-paid"}, (*questions)[0].Orders)

	require.Len(t, page.Data.Items, 7)
	assert.Nil(t, page.Data.PaymentsUnavailable)
	assert.Equal(t, map[string]any{
		"state": "paid", "provider": map[string]any{"fa": "\u0628\u0627\u0646\u06a9", "en": "First Bank"},
		"reference": "240011223344", "card": "6104-33**-****-1234", "paid_at": 1700000100.0,
		"price": 1000.0, "tax": 100.0, "total": 1100.0, "tax_percent": 10.0,
		"receipt_url": "https://pay.example.com/receipt?token=abc",
	}, page.item(t, "pack-paid")["payment"])
	assert.Equal(t, map[string]any{
		"state": "failed", "provider": map[string]any{"en": "First Bank"}, "price": 1000.0, "tax": 100.0,
		"total": 1100.0, "tax_percent": 10.0, "result": map[string]any{"fa": "\u0644\u063a\u0648"}, "code": "17",
	}, page.item(t, "pack-failed")["payment"], "an address that is not a web page is dropped")
	assert.Equal(t, map[string]any{"state": "unpaid"}, page.item(t, "pack-abandoned")["payment"])
	assert.NotContains(t, page.item(t, "pack-before-records"), "payment")
	assert.NotContains(t, page.item(t, "pack-stripe"), "payment")
	assert.NotContains(t, page.item(t, "plan-stripe"), "payment")

	planRow := page.item(t, "plan-paid")
	assert.Equal(t, "Monthly 25M", planRow["plan_title"])
	assert.Equal(t, "processing", page.payment(t, "plan-paid")["state"])
	assert.NotContains(t, page.item(t, "pack-paid"), "plan_title")
}

// The address where a payment can be continued reaches the order history only
// when it is a web address, as the address of a receipt does.
func TestOrderHistoryKeepsAContinueAddressOnlyWhenItIsAWebAddress(t *testing.T) {
	identity := setupOrderHistory(t)
	startOrderPaymentRecords(t, `{
		"pack-abandoned": {"state":"unpaid","continue_url":"javascript:alert(1)"},
		"plan-paid": {"state":"unpaid","continue_url":"/continue?order=plan-paid"},
		"pack-failed": {"state":"failed","code":"17","continue_url":"https://pay.example.com/continue?order=pack-failed"},
		"pack-paid": {"state":"unpaid","continue_url":"http://pay.example.com/continue?order=pack-paid"}
	}`)

	page := orderHistoryTestRequest(t, identity, "/api/user/topup/self?p=1&page_size=20", GetUserTopUps)

	assert.Equal(t, map[string]any{"state": "unpaid"}, page.item(t, "pack-abandoned")["payment"], "an address that is not a web page is dropped")
	assert.Equal(t, map[string]any{"state": "unpaid"}, page.item(t, "plan-paid")["payment"], "an address without a host is dropped")
	assert.Equal(t, map[string]any{
		"state": "failed", "code": "17", "continue_url": "https://pay.example.com/continue?order=pack-failed",
	}, page.item(t, "pack-failed")["payment"])
	assert.Equal(t, map[string]any{
		"state": "unpaid", "continue_url": "http://pay.example.com/continue?order=pack-paid",
	}, page.item(t, "pack-paid")["payment"])
}

func TestOrderHistoryIgnoresAnUnknownPaymentState(t *testing.T) {
	identity := setupOrderHistory(t)
	startOrderPaymentRecords(t, `{"pack-paid":{"state":"brand-new","total":1100}}`)

	page := orderHistoryTestRequest(t, identity, "/api/user/topup/self?p=1&page_size=20", GetUserTopUps)

	assert.NotContains(t, page.item(t, "pack-paid"), "payment")
}

func TestAdminOrderListShowsEveryBuyersPayments(t *testing.T) {
	identity := setupOrderHistory(t)
	startOrderPaymentRecords(t, orderPaymentTestRecords)

	page := orderHistoryTestRequest(t, identity, "/api/user/topup?p=1&page_size=20", GetAllTopUps)

	require.Len(t, page.Data.Items, 8)
	assert.Equal(t, "999", page.payment(t, "pack-of-another-buyer")["reference"])
	assert.Equal(t, "Monthly 25M", page.item(t, "plan-stripe")["plan_title"])
}

// The orders are listed whether or not the provider answers; the page says
// when the payments could not be read.
func TestOrderHistoryWithoutAnAnswerFromTheProvider(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"refused":    func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) },
		"not JSON":   func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "<html>") },
		"no records": func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{}`) },
		"redirected": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/elsewhere" {
				_, _ = io.WriteString(w, `{"orders":{"pack-paid":{"state":"paid"}}}`)
				return
			}
			http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
		},
	}
	for name, handler := range handlers {
		t.Run(name, func(t *testing.T) {
			identity := setupOrderHistory(t)
			server := httptest.NewServer(handler)
			t.Cleanup(server.Close)
			require.NoError(t, model.UpdateOption(orderPaymentLookupURLOption, server.URL))

			page := orderHistoryTestRequest(t, identity, "/api/user/topup/self?p=1&page_size=20", GetUserTopUps)

			require.Len(t, page.Data.Items, 7)
			require.NotNil(t, page.Data.PaymentsUnavailable)
			assert.True(t, *page.Data.PaymentsUnavailable)
			for _, item := range page.Data.Items {
				assert.NotContains(t, item, "payment")
			}
		})
	}
}

func TestOrderHistoryAsksNoProviderByDefault(t *testing.T) {
	identity := setupOrderHistory(t)

	page := orderHistoryTestRequest(t, identity, "/api/user/topup/self?p=1&page_size=20", GetUserTopUps)

	require.Len(t, page.Data.Items, 7)
	assert.Nil(t, page.Data.PaymentsUnavailable)
	for _, item := range page.Data.Items {
		assert.NotContains(t, item, "payment")
	}
}

// An order names its payment method as the buyer chose it on the purchase page.
func TestOrderHistoryNamesThePaymentMethod(t *testing.T) {
	identity := setupOrderHistory(t)
	require.NoError(t, model.DB.Model(&model.TopUp{}).Where("trade_no = ?", "pack-abandoned").Update("payment_method", "withdrawn").Error)

	page := orderHistoryTestRequest(t, identity, "/api/user/topup/self?p=1&page_size=20", GetUserTopUps)

	assert.Equal(t, "Online payment", page.item(t, "pack-paid")["payment_method_name"])
	assert.NotContains(t, page.item(t, "pack-abandoned"), "payment_method_name")
}

// How far back a buyer sees their own orders is the operator's choice.
func TestOrderHistoryReachesBackAsFarAsTheOperatorSays(t *testing.T) {
	for days, want := range map[string][]string{
		"":   {"today"},
		"90": {"today", "40-days"},
		"0":  {"today", "40-days", "400-days"},
	} {
		t.Run("days="+days, func(t *testing.T) {
			identity := setupOrderHistory(t)
			require.NoError(t, model.DB.Where("1 = 1").Delete(&model.TopUp{}).Error)
			now := common.GetTimestamp()
			for name, age := range map[string]int64{"today": 0, "40-days": 40, "400-days": 400} {
				require.NoError(t, model.DB.Create(&model.TopUp{UserId: identity.UserID, Amount: 1, TradeNo: "order-" + name,
					Status: common.TopUpStatusSuccess, CreateTime: now - age*24*60*60}).Error)
			}
			if days != "" {
				require.NoError(t, model.UpdateOption(orderHistoryDaysOption, days))
			}

			for _, query := range []string{"", "&keyword=order-%25"} {
				page := orderHistoryTestRequest(t, identity, "/api/user/topup/self?p=1&page_size=20"+query, GetUserTopUps)
				var listed []string
				for _, item := range page.Data.Items {
					listed = append(listed, item["trade_no"].(string)[len("order-"):])
				}
				assert.ElementsMatch(t, want, listed, "query %q", query)
				assert.Equal(t, len(want), page.Data.Total, "query %q", query)
			}
		})
	}
}

func TestOrderHistoryOptionsRefuseWhatCannotWork(t *testing.T) {
	setupOrderHistory(t)
	for key, values := range map[string][]string{
		orderPaymentLookupURLOption: {"pay.example.com/orders", "/orders", "ftp://pay.example.com/orders", "https://", " "},
		orderHistoryDaysOption:      {"", "-1", "1.5", "all", "100001"},
	} {
		for _, value := range values {
			before := maps.Clone(common.OptionMap)
			assert.Error(t, model.UpdateOption(key, value), "%s = %q", key, value)
			assert.Equal(t, before, common.OptionMap)
		}
	}
	for key, values := range map[string][]string{
		orderPaymentLookupURLOption: {"http://127.0.0.1:8080/orders", "https://pay.example.com/orders", ""},
		orderHistoryDaysOption:      {"0", "30", "365"},
	} {
		for _, value := range values {
			assert.NoError(t, model.UpdateOption(key, value), "%s = %q", key, value)
		}
	}
}
