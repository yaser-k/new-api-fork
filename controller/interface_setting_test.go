package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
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
		assert.Equal(t, []any{}, data["pricing_currency_views"])
		assert.Equal(t, false, data["quota_usd_view"])
	})

	t.Run("set through their option keys, the four fields are answered", func(t *testing.T) {
		require.NoError(t, config.UpdateConfigFromMap(setting, map[string]string{
			"text_overrides":            `{"xx":{"Balance":"B2"}}`,
			"payment_currency_names":    `{"xx":"Coin"}`,
			"plan_price_by_topup_price": "true",
			"payment_tax_percent":       "10",
			"purchase_help_link":        "https://docs.example.com/buying",
			"purchase_notice_link":      "/user-agreement",
			"pricing_currency_views":    `["CUSTOM","USD","site"]`,
			"quota_usd_view":            "true",
		}))

		data := status(t)
		assert.Equal(t, map[string]any{"xx": map[string]any{"Balance": "B2"}}, data["interface_text_overrides"])
		assert.Equal(t, map[string]any{"xx": "Coin"}, data["payment_currency_names"])
		assert.Equal(t, true, data["plan_price_by_topup_price"])
		assert.Equal(t, float64(10), data["payment_tax_percent"])
		assert.Equal(t, "https://docs.example.com/buying", data["purchase_help_link"])
		assert.Equal(t, "/user-agreement", data["purchase_notice_link"])
		assert.Equal(t, []any{"CUSTOM", "USD", "site"}, data["pricing_currency_views"])
		assert.Equal(t, true, data["quota_usd_view"])
	})

	t.Run("the views and the US dollar reading are set one without the other", func(t *testing.T) {
		require.NoError(t, config.UpdateConfigFromMap(setting, map[string]string{
			"pricing_currency_views": `[]`,
		}))
		data := status(t)
		assert.Equal(t, []any{}, data["pricing_currency_views"])
		assert.Equal(t, true, data["quota_usd_view"])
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

func TestPurchaseNoticeLinkForm(t *testing.T) {
	body, err := common.Marshal(map[string]string{
		"key":   "interface_setting.purchase_notice_link",
		"value": "//other.example.com/terms",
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
	assert.Contains(t, payload.Message, "purchase notice link")
}

// The pricing pages' views are an ordered list of known names, saved as
// interface_setting.pricing_currency_views. A list the pages could not offer as
// it stands is refused where it is saved, and nothing is stored.
func TestPricingCurrencyViewsOption(t *testing.T) {
	const (
		optionKey = "interface_setting.pricing_currency_views"
		message   = "Pricing currency views must be a JSON array of CUSTOM, USD and site, each at most once"
	)
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	original := *operation_setting.GetInterfaceSetting()
	originalOptionMap := common.OptionMap
	t.Cleanup(func() {
		*operation_setting.GetInterfaceSetting() = original
		common.OptionMap = originalOptionMap
	})
	common.OptionMap = map[string]string{}
	views := func(t *testing.T) string {
		setting, err := config.ConfigToMap(config.GlobalConfig.Get("interface_setting"))
		require.NoError(t, err)
		return setting["pricing_currency_views"]
	}

	for _, value := range []string{
		``,
		`null`,
		`"USD"`,
		`{"USD":true}`,
		`[1]`,
		`[null]`,
		`["EUR"]`,
		`["usd"]`,
		`["USD",""]`,
		`["USD","site","USD"]`,
	} {
		t.Run("saving refuses "+value, func(t *testing.T) {
			require.EqualError(t, model.UpdateOption(optionKey, value), message)
			var stored int64
			require.NoError(t, db.Model(&model.Option{}).Where(&model.Option{Key: optionKey}).Count(&stored).Error)
			assert.Zero(t, stored)
			assert.Equal(t, `[]`, views(t))
		})
	}

	for _, value := range []string{`["site","CUSTOM","USD"]`, `["USD"]`, `[]`} {
		t.Run("saving keeps "+value+" in its order", func(t *testing.T) {
			require.NoError(t, model.UpdateOption(optionKey, value))
			assert.Equal(t, value, views(t))
		})
	}
}

// The purchase page's plan tabs are an ordered list an administrator saves as
// payment_setting.subscription_plan_tabs. A malformed list is refused where it
// is saved, with a message that says why, and a stored value that does not
// parse leaves no tab. /api/status answers the list.
func TestSubscriptionPlanTabsOption(t *testing.T) {
	const optionKey = "payment_setting.subscription_plan_tabs"
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	originalPayment := *operation_setting.GetPaymentSetting()
	originalOptionMap := common.OptionMap
	t.Cleanup(func() {
		*operation_setting.GetPaymentSetting() = originalPayment
		common.OptionMap = originalOptionMap
	})
	common.OptionMap = map[string]string{}

	save := func(t *testing.T, value string) (bool, string) {
		body, err := common.Marshal(map[string]string{"key": optionKey, "value": value})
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
		return payload.Success, payload.Message
	}
	statusTabs := func(t *testing.T) any {
		response := httptest.NewRecorder()
		context, _ := gin.CreateTestContext(response)
		context.Request = httptest.NewRequest(http.MethodGet, "/api/status", nil)
		GetStatus(context)
		var payload struct {
			Data map[string]any `json:"data"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
		return payload.Data["subscription_plan_tabs"]
	}

	const (
		notAList    = "Subscription plan tabs must be a JSON array of objects, each with a group name and optionally a label and a tagline"
		notTexts    = "The label and the tagline of a subscription plan tab must each be a JSON object of texts by language code"
		textTooLong = "Each label and tagline of a subscription plan tab is limited to 100 characters"
	)
	// 100 characters, each of them more than one byte long.
	longest := strings.Repeat("é", 100)
	refused := []struct {
		name    string
		value   string
		message string
	}{
		{"nothing", ``, notAList},
		{"null", `null`, notAList},
		{"an object", `{"group":"pro"}`, notAList},
		{"a text", `"pro"`, notAList},
		{"a list of group names", `["pro"]`, notAList},
		{"a list with a null", `[null]`, notAList},
		{"a tab without a group", `[{"label":{"en":"Pro"}}]`, notAList},
		{"a group that is not a text", `[{"group":1}]`, notAList},
		{"a member the tab does not have", `[{"group":"pro","labels":{"en":"Pro"}}]`, notAList},
		{"the same group twice", `[{"group":"pro"},{"group":""},{"group":"pro"}]`, `Subscription plan tabs name the group "pro" more than once`},
		{"the empty group twice", `[{"group":""},{"group":" "}]`, `Subscription plan tabs name the group "" more than once`},
		{"a label that is one text", `[{"group":"pro","label":"Pro"}]`, notTexts},
		{"a label that is a list", `[{"group":"pro","label":["Pro"]}]`, notTexts},
		{"a label text that is a number", `[{"group":"pro","label":{"en":1}}]`, notTexts},
		{"a tagline that is one text", `[{"group":"pro","tagline":"For heavy use"}]`, notTexts},
		{"a tagline that is null", `[{"group":"pro","tagline":null}]`, notTexts},
		{"a label one character too long", `[{"group":"pro","label":{"en":"` + longest + `é"}}]`, textTooLong},
		{"a tagline one character too long", `[{"group":"pro","tagline":{"en":"Pro","xx":"` + longest + `é"}}]`, textTooLong},
	}
	for _, tc := range refused {
		t.Run("saving refuses "+tc.name, func(t *testing.T) {
			success, message := save(t, tc.value)
			assert.False(t, success)
			assert.Equal(t, tc.message, message)
			var stored int64
			require.NoError(t, db.Model(&model.Option{}).Where(&model.Option{Key: optionKey}).Count(&stored).Error)
			assert.Zero(t, stored)
		})
	}

	t.Run("unset, status answers an empty list", func(t *testing.T) {
		assert.Equal(t, []any{}, statusTabs(t))
	})

	t.Run("a saved list is answered in its order, with its labels and taglines", func(t *testing.T) {
		success, message := save(t, `[
			{"group": "", "label": {"en": "General", "xx": "Gen"}, "tagline": {"en": "Everyday use"}},
			{"group": " pro ", "label": {"en": "`+longest+`"}, "tagline": {"en": "`+longest+`"}},
			{"group": "eco"}
		]`)
		require.True(t, success, message)
		assert.Equal(t, []any{
			map[string]any{"group": "", "label": map[string]any{"en": "General", "xx": "Gen"}, "tagline": map[string]any{"en": "Everyday use"}},
			map[string]any{"group": "pro", "label": map[string]any{"en": longest}, "tagline": map[string]any{"en": longest}},
			map[string]any{"group": "eco"},
		}, statusTabs(t))
	})

	for name, stored := range map[string]string{
		"is not JSON":           `[{"group":`,
		"is not a list":         `{"group":"pro"}`,
		"names a group twice":   `[{"group":"pro"},{"group":"pro"}]`,
		"has a malformed label": `[{"group":"eco"},{"group":"pro","label":"Pro"}]`,
	} {
		t.Run("a stored value that "+name+" leaves no tab", func(t *testing.T) {
			*operation_setting.GetPaymentSetting() = originalPayment
			require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("payment_setting"), map[string]string{
				"subscription_plan_tabs": stored,
			}))
			assert.Equal(t, []any{}, statusTabs(t))
		})
	}

	t.Run("an empty list is saved and clears the tabs", func(t *testing.T) {
		success, message := save(t, `[{"group":"pro"}]`)
		require.True(t, success, message)
		require.Len(t, statusTabs(t), 1)
		success, message = save(t, `[]`)
		require.True(t, success, message)
		assert.Equal(t, []any{}, statusTabs(t))
	})
}
