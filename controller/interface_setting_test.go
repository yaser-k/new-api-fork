package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInterfaceSettingExposedInStatus(t *testing.T) {
	setting := operation_setting.GetInterfaceSetting()
	original := *setting
	originalOptionMap := common.OptionMap
	t.Cleanup(func() {
		*setting = original
		common.OptionMap = originalOptionMap
	})
	common.OptionMap = map[string]string{}

	status := func(t *testing.T) map[string]any {
		response := httptest.NewRecorder()
		context, _ := gin.CreateTestContext(response)
		context.Request = httptest.NewRequest(http.MethodGet, "/api/status", nil)

		GetStatus(context)

		var payload struct {
			Success bool           `json:"success"`
			Data    map[string]any `json:"data"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
		require.True(t, payload.Success)
		return payload.Data
	}

	t.Run("unset, the four fields are empty or zero", func(t *testing.T) {
		data := status(t)
		assert.Equal(t, map[string]any{}, data["interface_text_overrides"])
		assert.Equal(t, map[string]any{}, data["payment_currency_names"])
		assert.Equal(t, false, data["plan_price_by_topup_price"])
		assert.Equal(t, float64(0), data["payment_tax_percent"])
		assert.Equal(t, "", data["purchase_help_link"])
		assert.Equal(t, "", data["purchase_notice_link"])
		assert.Equal(t, "", data["purchase_footer_html"])
	})

	t.Run("set through their option keys, the four fields are answered", func(t *testing.T) {
		require.NoError(t, config.UpdateConfigFromMap(setting, map[string]string{
			"text_overrides":            `{"xx":{"Balance":"B2"}}`,
			"payment_currency_names":    `{"xx":"Coin"}`,
			"plan_price_by_topup_price": "true",
			"payment_tax_percent":       "10",
			"purchase_help_link":        "https://docs.example.com/buying",
			"purchase_notice_link":      "/user-agreement",
			"purchase_footer_html":      "<p>Example Ltd</p>",
		}))

		data := status(t)
		assert.Equal(t, map[string]any{"xx": map[string]any{"Balance": "B2"}}, data["interface_text_overrides"])
		assert.Equal(t, map[string]any{"xx": "Coin"}, data["payment_currency_names"])
		assert.Equal(t, true, data["plan_price_by_topup_price"])
		assert.Equal(t, float64(10), data["payment_tax_percent"])
		assert.Equal(t, "https://docs.example.com/buying", data["purchase_help_link"])
		assert.Equal(t, "/user-agreement", data["purchase_notice_link"])
		assert.Equal(t, "<p>Example Ltd</p>", data["purchase_footer_html"])
	})
}

func TestTextOverridesLimits(t *testing.T) {
	overrides := func(keys int, text string) string {
		entries := make(map[string]string, keys)
		for i := range keys {
			entries["key "+common.Interface2String(i)] = text
		}
		value, err := common.Marshal(map[string]map[string]string{"xx": entries})
		require.NoError(t, err)
		return string(value)
	}
	// 500 characters, each of them more than one byte long.
	longestText := strings.Repeat("é", 500)

	tests := []struct {
		name    string
		value   string
		wantErr bool
	}{
		{name: "500 keys of 500 characters are kept", value: overrides(500, longestText)},
		{name: "an empty object clears the setting", value: `{}`},
		{name: "501 keys in one language are refused", value: overrides(501, "text"), wantErr: true},
		{name: "a text of 501 characters is refused", value: overrides(1, longestText+"é"), wantErr: true},
		{name: "a value that is not an object of objects is refused", value: `{"xx":"text"}`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := operation_setting.ValidateInterfaceTextOverrides(tt.value)
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			assert.NoError(t, err)
		})
	}

	t.Run("saving the option refuses a value over the limit", func(t *testing.T) {
		body, err := common.Marshal(map[string]string{
			"key":   "interface_setting.text_overrides",
			"value": overrides(501, "text"),
		})
		require.NoError(t, err)
		response := httptest.NewRecorder()
		context, _ := gin.CreateTestContext(response)
		context.Request = httptest.NewRequest(http.MethodPut, "/api/option/", strings.NewReader(string(body)))

		UpdateOption(context)

		var payload struct {
			Success bool   `json:"success"`
			Message string `json:"message"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
		assert.False(t, payload.Success)
		assert.Contains(t, payload.Message, "500")
	})
}

func TestPaymentTaxPercentRange(t *testing.T) {
	tests := []struct {
		value   string
		wantErr bool
	}{
		{value: "0"},
		{value: "10"},
		{value: "7.5"},
		{value: "100"},
		{value: "-1", wantErr: true},
		{value: "100.5", wantErr: true},
		{value: "NaN", wantErr: true},
		{value: "Inf", wantErr: true},
		{value: "ten", wantErr: true},
		{value: "", wantErr: true},
	}
	for _, tt := range tests {
		t.Run("a percent of "+tt.value, func(t *testing.T) {
			err := operation_setting.ValidateInterfacePaymentTaxPercent(tt.value)
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			assert.NoError(t, err)
		})
	}

	t.Run("saving the option refuses a value that is not a number", func(t *testing.T) {
		body, err := common.Marshal(map[string]string{
			"key":   "interface_setting.payment_tax_percent",
			"value": "NaN",
		})
		require.NoError(t, err)
		response := httptest.NewRecorder()
		context, _ := gin.CreateTestContext(response)
		context.Request = httptest.NewRequest(http.MethodPut, "/api/option/", strings.NewReader(string(body)))

		UpdateOption(context)

		var payload struct {
			Success bool   `json:"success"`
			Message string `json:"message"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
		assert.False(t, payload.Success)
		assert.Contains(t, payload.Message, "0 to 100")
	})
}

func TestPurchaseHelpLinkForm(t *testing.T) {
	tests := []struct {
		value   string
		wantErr bool
	}{
		{value: ""},
		{value: "https://docs.example.com/buying"},
		{value: "http://docs.example.com/buying?lang=xx#units"},
		{value: "/docs/buying"},
		{value: "docs/buying", wantErr: true},
		{value: "//other.example.com/buying", wantErr: true},
		{value: "/\\other.example.com", wantErr: true},
		{value: "javascript:alert(1)", wantErr: true},
		{value: "ftp://docs.example.com/buying", wantErr: true},
		{value: "https://", wantErr: true},
		{value: "https://docs.example.com/a b", wantErr: true},
		{value: "https://docs.example.com/" + strings.Repeat("a", 2048), wantErr: true},
	}
	for _, tt := range tests {
		t.Run("a link of "+tt.value[:min(len(tt.value), 48)], func(t *testing.T) {
			// The notice link takes the same forms as the help link.
			for _, validate := range []func(string) error{
				operation_setting.ValidateInterfacePurchaseHelpLink,
				operation_setting.ValidateInterfacePurchaseNoticeLink,
			} {
				err := validate(tt.value)
				if tt.wantErr {
					assert.Error(t, err)
					continue
				}
				assert.NoError(t, err)
			}
		})
	}

	t.Run("saving the option refuses a link that is not a web address", func(t *testing.T) {
		body, err := common.Marshal(map[string]string{
			"key":   "interface_setting.purchase_help_link",
			"value": "javascript:alert(1)",
		})
		require.NoError(t, err)
		response := httptest.NewRecorder()
		context, _ := gin.CreateTestContext(response)
		context.Request = httptest.NewRequest(http.MethodPut, "/api/option/", strings.NewReader(string(body)))

		UpdateOption(context)

		var payload struct {
			Success bool   `json:"success"`
			Message string `json:"message"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
		assert.False(t, payload.Success)
		assert.Contains(t, payload.Message, "http")
	})
}

func TestPurchaseFooterHTMLLength(t *testing.T) {
	assert.NoError(t, operation_setting.ValidateInterfacePurchaseFooterHTML(""))
	assert.NoError(t, operation_setting.ValidateInterfacePurchaseFooterHTML(strings.Repeat("é", 10000)))
	assert.Error(t, operation_setting.ValidateInterfacePurchaseFooterHTML(strings.Repeat("é", 10001)))

	for key, value := range map[string]string{
		"interface_setting.purchase_notice_link": "//other.example.com/terms",
		"interface_setting.purchase_footer_html": strings.Repeat("a", 10001),
	} {
		t.Run("saving "+key+" refuses a value outside its form", func(t *testing.T) {
			body, err := common.Marshal(map[string]string{"key": key, "value": value})
			require.NoError(t, err)
			response := httptest.NewRecorder()
			context, _ := gin.CreateTestContext(response)
			context.Request = httptest.NewRequest(http.MethodPut, "/api/option/", strings.NewReader(string(body)))

			UpdateOption(context)

			var payload struct {
				Success bool   `json:"success"`
				Message string `json:"message"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
			assert.False(t, payload.Success)
			assert.Contains(t, payload.Message, "purchase")
		})
	}
}
