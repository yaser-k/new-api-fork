package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The console learns from /api/status whether an Epay payment form is sent in
// the window the buyer is in: not unless the operator saved the option.
func TestStatusSaysWhetherEpayPaymentsStayInTheWindow(t *testing.T) {
	setupSecurityEnrollmentTest(t)
	payment := operation_setting.GetPaymentSetting()
	originalPayment, originalOptions := *payment, common.OptionMap
	t.Cleanup(func() {
		*payment, common.OptionMap = originalPayment, originalOptions
	})
	common.OptionMap = map[string]string{}

	status := func() map[string]any {
		response := httptest.NewRecorder()
		context, _ := gin.CreateTestContext(response)
		context.Request = httptest.NewRequest(http.MethodGet, "/api/status", nil)
		GetStatus(context)
		var payload struct {
			Data map[string]any `json:"data"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
		return payload.Data
	}

	assert.Equal(t, false, status()["epay_same_window"], "off until it is saved")

	require.NoError(t, model.UpdateOption("payment_setting.epay_same_window", "true"))
	assert.Equal(t, true, status()["epay_same_window"])

	require.NoError(t, model.UpdateOption("payment_setting.epay_same_window", "false"))
	assert.Equal(t, false, status()["epay_same_window"])
}
