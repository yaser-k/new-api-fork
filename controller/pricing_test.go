package controller

import (
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPricingVisibleGroups(t *testing.T) {
	usable := map[string]string{"default": "Default"}
	ratios := map[string]float64{"default": 1, "premium": 1.5}
	pricing := []model.Pricing{
		{ModelName: "shared", EnableGroup: []string{"default", "premium"}},
		{ModelName: "premium-only", EnableGroup: []string{"premium"}},
		{ModelName: "unpriced-group", EnableGroup: []string{"internal"}},
	}

	tests := []struct {
		name       string
		showAll    bool
		wantGroups map[string]string
		wantModels map[string][]string
	}{
		{
			name:       "usable groups only by default",
			showAll:    false,
			wantGroups: map[string]string{"default": "Default"},
			wantModels: map[string][]string{"shared": {"default"}},
		},
		{
			name:       "every group with a ratio when enabled",
			showAll:    true,
			wantGroups: map[string]string{"default": "Default", "premium": "premium"},
			wantModels: map[string][]string{"shared": {"default", "premium"}, "premium-only": {"premium"}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			groups := pricingVisibleGroups(usable, ratios, tt.showAll, nil)
			assert.Equal(t, tt.wantGroups, groups)

			models := map[string][]string{}
			for _, item := range filterPricingByUsableGroups(pricing, groups) {
				models[item.ModelName] = item.EnableGroup
			}
			assert.Equal(t, tt.wantModels, models)
			assert.Equal(t, map[string]string{"default": "Default"}, usable, "the viewer's usable groups must not change")
		})
	}
}

// The pricing page lists more groups than the viewer may use when every group
// is shown, so the response also names the viewer's own groups for the card
// headline, and a hidden group is listed only to viewers who may use it. Group
// labels follow the listed groups, so a hidden group's label stays hidden too,
// and so do the notes above the model list. The viewer's group is named only
// when it is listed: the group a new account is created in is not listed to
// visitors here.
func TestPricingGroupsForViewer(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	originalGroups := setting.UserUsableGroups2JSONString()
	originalRatios := ratio_setting.GroupRatio2JSONString()
	originalGeneral := *operation_setting.GetGeneralSetting()
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalRatios))
		*operation_setting.GetGeneralSetting() = originalGeneral
		model.InvalidatePricingCache()
	})
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"standard":"Standard"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"standard":1,"partner":1.5,"internal":0.5}`))
	require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("general_setting"), map[string]string{
		"pricing_show_all_groups": "true",
		"pricing_hidden_groups":   `["internal"]`,
		"pricing_group_labels":    `{"standard":{"en":"Standard"},"partner":{"en":"Partner","fr":"Partenaire"},"internal":{"en":"Internal"}}`,
		"pricing_group_notes":     `{"standard":{"en":"Standard prices"},"partner":{"en":"Partner prices","fr":"Prix partenaire"},"internal":{"en":"Internal prices"}}`,
	}))
	require.NoError(t, db.Create(&[]model.Ability{
		{Model: "standard-model", Group: "standard", ChannelId: 1, Enabled: true},
		{Model: "partner-model", Group: "partner", ChannelId: 1, Enabled: true},
		{Model: "internal-model", Group: "internal", ChannelId: 1, Enabled: true},
	}).Error)
	model.InvalidatePricingCache()

	tests := []struct {
		name       string
		userGroup  string
		wantOwn    []string
		wantViewer string
		wantListed []string
		wantModels []string
		wantLabels []string
	}{
		{
			name:       "visitor",
			wantOwn:    []string{"standard"},
			wantListed: []string{"partner", "standard"},
			wantModels: []string{"partner-model", "standard-model"},
			wantLabels: []string{"partner", "standard"},
		},
		{
			name:       "signed-in user of another group",
			userGroup:  "partner",
			wantOwn:    []string{"partner", "standard"},
			wantViewer: "partner",
			wantListed: []string{"partner", "standard"},
			wantModels: []string{"partner-model", "standard-model"},
			wantLabels: []string{"partner", "standard"},
		},
		{
			name:       "signed-in user of a hidden group",
			userGroup:  "internal",
			wantOwn:    []string{"internal", "standard"},
			wantViewer: "internal",
			wantListed: []string{"internal", "partner", "standard"},
			wantModels: []string{"internal-model", "partner-model", "standard-model"},
			wantLabels: []string{"internal", "partner", "standard"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodGet, "/api/pricing", nil)
			if tt.userGroup != "" {
				common.SetContextKey(ctx, constant.ContextKeyUserGroup, tt.userGroup)
			}
			GetPricing(ctx)
			require.Equal(t, http.StatusOK, recorder.Code)

			var response struct {
				Data        []model.Pricing              `json:"data"`
				UsableGroup map[string]string            `json:"usable_group"`
				OwnGroups   []string                     `json:"own_groups"`
				ViewerGroup string                       `json:"viewer_group"`
				GroupLabels map[string]map[string]string `json:"group_labels"`
				GroupNotes  map[string]map[string]string `json:"group_notes"`
			}
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
			assert.Equal(t, tt.wantOwn, response.OwnGroups)
			assert.Equal(t, tt.wantViewer, response.ViewerGroup)
			assert.ElementsMatch(t, tt.wantListed, slices.Collect(maps.Keys(response.UsableGroup)))
			assert.ElementsMatch(t, tt.wantLabels, slices.Collect(maps.Keys(response.GroupLabels)))
			assert.Equal(t, map[string]string{"en": "Partner", "fr": "Partenaire"}, response.GroupLabels["partner"])
			assert.ElementsMatch(t, tt.wantLabels, slices.Collect(maps.Keys(response.GroupNotes)))
			assert.Equal(t, map[string]string{"en": "Partner prices", "fr": "Prix partenaire"}, response.GroupNotes["partner"])
			models := make([]string, 0, len(response.Data))
			for _, item := range response.Data {
				models = append(models, item.ModelName)
			}
			assert.ElementsMatch(t, tt.wantModels, models)
		})
	}
}

// With no group chosen, a model card heads with the price of the viewer's own
// user group when the model is enabled in it, even when another group the
// viewer may use is cheaper: a signed-in viewer's group, or for a visitor the
// group a new account is created in. A model not enabled in that group keeps
// the lowest ratio among the viewer's usable groups it has, then among all of
// its groups. The response names that group as viewer_group.
func TestPricingHeadsWithViewerGroup(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	originalGroups := setting.UserUsableGroups2JSONString()
	originalRatios := ratio_setting.GroupRatio2JSONString()
	originalGroupRatios := ratio_setting.GroupGroupRatio2JSONString()
	originalGeneral := *operation_setting.GetGeneralSetting()
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalRatios))
		require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(originalGroupRatios))
		*operation_setting.GetGeneralSetting() = originalGeneral
		model.InvalidatePricingCache()
	})
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","partner":"Partner"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":2,"partner":1,"internal":0.5,"standard":3}`))
	// A partner user pays less in default than in its own group.
	require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(`{"partner":{"default":0.5}}`))
	require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("general_setting"), map[string]string{
		"pricing_show_all_groups": "true",
	}))
	require.NoError(t, db.Create(&[]model.Ability{
		{Model: "both-groups-model", Group: "default", ChannelId: 1, Enabled: true},
		{Model: "both-groups-model", Group: "partner", ChannelId: 1, Enabled: true},
		{Model: "partner-model", Group: "partner", ChannelId: 1, Enabled: true},
		{Model: "other-groups-model", Group: "standard", ChannelId: 1, Enabled: true},
		{Model: "other-groups-model", Group: "internal", ChannelId: 1, Enabled: true},
	}).Error)
	model.InvalidatePricingCache()

	// The group a new account is created in.
	account := model.User{Username: "new-account"}
	require.NoError(t, db.Create(&account).Error)
	require.NoError(t, db.First(&account, account.Id).Error)
	require.Equal(t, "default", account.Group)

	tests := []struct {
		name          string
		userGroup     string
		wantViewer    string
		wantHeadlines map[string]string
	}{
		{
			name:       "visitor",
			wantViewer: account.Group,
			wantHeadlines: map[string]string{
				"both-groups-model":  "default",
				"partner-model":      "partner",
				"other-groups-model": "internal",
			},
		},
		{
			name:       "signed-in user of partner",
			userGroup:  "partner",
			wantViewer: "partner",
			wantHeadlines: map[string]string{
				"both-groups-model":  "partner",
				"partner-model":      "partner",
				"other-groups-model": "internal",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			role := 0
			if tt.userGroup != "" {
				role = common.RoleCommonUser
			}
			var response struct {
				ViewerGroup string `json:"viewer_group"`
				Data        []struct {
					ModelName     string `json:"model_name"`
					HeadlineGroup string `json:"headline_group"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(servePricingAs(t, tt.userGroup, role), &response))
			assert.Equal(t, tt.wantViewer, response.ViewerGroup)
			headlines := make(map[string]string, len(response.Data))
			for _, row := range response.Data {
				headlines[row.ModelName] = row.HeadlineGroup
			}
			assert.Equal(t, tt.wantHeadlines, headlines)
		})
	}
}

// Group labels are stored as one general setting. It is empty until set, a
// value that is not an object of groups, each an object of labels by language
// code, is refused when saved, and the pricing page then lists no labels.
func TestPricingGroupLabelsOption(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.SystemTask{}))
	originalGeneral := *operation_setting.GetGeneralSetting()
	common.OptionMapRWMutex.Lock()
	originalOptions := common.OptionMap
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		*operation_setting.GetGeneralSetting() = originalGeneral
		common.OptionMapRWMutex.Lock()
		common.OptionMap = originalOptions
		common.OptionMapRWMutex.Unlock()
		model.InvalidatePricingCache()
	})
	const optionKey = "general_setting.pricing_group_labels"

	stored, err := config.ConfigToMap(config.GlobalConfig.Get("general_setting"))
	require.NoError(t, err)
	assert.Equal(t, "{}", stored["pricing_group_labels"], "default value")

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/pricing", nil)
	GetPricing(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)
	var response map[string]common.RawMessage
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.JSONEq(t, "{}", string(response["group_labels"]), "no labels set")

	for _, value := range []string{
		`not json`,
		`[]`,
		`null`,
		`{"standard":"Standard"}`,
		`{"standard":null}`,
		`{"standard":{"en":1}}`,
	} {
		assert.Error(t, model.UpdateOption(optionKey, value), value)
	}
	stored, err = config.ConfigToMap(config.GlobalConfig.Get("general_setting"))
	require.NoError(t, err)
	assert.Equal(t, "{}", stored["pricing_group_labels"], "a refused value changes nothing")

	value := `{"standard":{"en":"Standard","fr":"Standard FR"}}`
	require.NoError(t, model.UpdateOption(optionKey, value))
	stored, err = config.ConfigToMap(config.GlobalConfig.Get("general_setting"))
	require.NoError(t, err)
	assert.JSONEq(t, value, stored["pricing_group_labels"])
}

// The notes above the model list are stored like the group labels, with a limit
// on each text, because every visitor's page reads them.
func TestPricingGroupNotesOption(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	originalGeneral := *operation_setting.GetGeneralSetting()
	common.OptionMapRWMutex.Lock()
	originalOptions := common.OptionMap
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		*operation_setting.GetGeneralSetting() = originalGeneral
		common.OptionMapRWMutex.Lock()
		common.OptionMap = originalOptions
		common.OptionMapRWMutex.Unlock()
		model.InvalidatePricingCache()
	})
	const (
		optionKey  = "general_setting.pricing_group_notes"
		notObjects = "Pricing group notes must be a JSON object of groups, each an object of texts by language code"
		tooLong    = "Each pricing group note is limited to 500 characters"
	)
	// 500 characters, each of them more than one byte long.
	longest := strings.Repeat("é", 500)

	var response map[string]common.RawMessage
	require.NoError(t, common.Unmarshal(servePricingAs(t, "", 0), &response))
	assert.JSONEq(t, "{}", string(response["group_notes"]), "no notes set")

	for value, message := range map[string]string{
		`not json`:                        notObjects,
		`[]`:                              notObjects,
		`null`:                            notObjects,
		`{"standard":"A note"}`:           notObjects,
		`{"standard":null}`:               notObjects,
		`{"standard":{"en":1}}`:           notObjects,
		`{"a":{"en":"` + longest + `é"}}`: tooLong,
		`{"a":{"en":"Short","fr":"` + longest + `é"}}`: tooLong,
	} {
		assert.EqualError(t, model.UpdateOption(optionKey, value), message, value)
	}
	stored, err := config.ConfigToMap(config.GlobalConfig.Get("general_setting"))
	require.NoError(t, err)
	assert.Equal(t, "{}", stored["pricing_group_notes"], "a refused value changes nothing")

	value := `{"standard":{"en":"Standard prices","fr":"` + longest + `"}}`
	require.NoError(t, model.UpdateOption(optionKey, value))
	stored, err = config.ConfigToMap(config.GlobalConfig.Get("general_setting"))
	require.NoError(t, err)
	assert.JSONEq(t, value, stored["pricing_group_notes"])
}

const groupPricesPluginKey = "zz-group-prices-probe"

// setupGroupPricesFixture prices one model of each kind for the pricing page:
// a ratio model with cache, image and audio rates, a per-request model, a
// two-tier expression shown through a public expression, an output-only
// expression, a ratio model whose plugin declares a usage schema, a model
// whose plugin has its own task price, a model priced by plugin task usage
// and an image model with a keyed price that a channel also lists as a model.
// Visitors may use the standard group; a signed-in partner user pays its own
// rate for the standard group.
func setupGroupPricesFixture(t *testing.T) {
	t.Helper()
	db := setupModelListControllerTestDB(t)
	originals := map[string]string{
		"groups":           setting.UserUsableGroups2JSONString(),
		"group":            ratio_setting.GroupRatio2JSONString(),
		"group_group":      ratio_setting.GroupGroupRatio2JSONString(),
		"model":            ratio_setting.ModelRatio2JSONString(),
		"completion":       ratio_setting.CompletionRatio2JSONString(),
		"cache":            ratio_setting.CacheRatio2JSONString(),
		"create_cache":     ratio_setting.CreateCacheRatio2JSONString(),
		"image":            ratio_setting.ImageRatio2JSONString(),
		"audio":            ratio_setting.AudioRatio2JSONString(),
		"audio_completion": ratio_setting.AudioCompletionRatio2JSONString(),
		"price":            ratio_setting.ModelPrice2JSONString(),
	}
	savedConfig := config.GlobalConfig.ExportAllConfigs()
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originals["groups"]))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originals["group"]))
		require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(originals["group_group"]))
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(originals["model"]))
		require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(originals["completion"]))
		require.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(originals["cache"]))
		require.NoError(t, ratio_setting.UpdateCreateCacheRatioByJSONString(originals["create_cache"]))
		require.NoError(t, ratio_setting.UpdateImageRatioByJSONString(originals["image"]))
		require.NoError(t, ratio_setting.UpdateAudioRatioByJSONString(originals["audio"]))
		require.NoError(t, ratio_setting.UpdateAudioCompletionRatioByJSONString(originals["audio_completion"]))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(originals["price"]))
		require.NoError(t, config.GlobalConfig.LoadFromDB(savedConfig))
		model.InvalidatePricingCache()
	})

	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"standard":"Standard"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"standard":1,"partner":1.5,"internal":0.5}`))
	require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(`{"partner":{"standard":0.8}}`))
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"zz-ratio-model":1.5,"zz-schema-model":2,"zz-task-model":1}`))
	require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(`{"zz-ratio-model":4,"zz-schema-model":3}`))
	require.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(`{"zz-ratio-model":0.1}`))
	require.NoError(t, ratio_setting.UpdateCreateCacheRatioByJSONString(`{"zz-ratio-model":1.25}`))
	require.NoError(t, ratio_setting.UpdateImageRatioByJSONString(`{"zz-ratio-model":2}`))
	require.NoError(t, ratio_setting.UpdateAudioRatioByJSONString(`{"zz-ratio-model":3}`))
	require.NoError(t, ratio_setting.UpdateAudioCompletionRatioByJSONString(`{"zz-ratio-model":2}`))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"zz-request-model":0.04,"zz-image-model":0.04,"zz-image-model#1024X1024":0.08}`))
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode": `{"zz-tiered-model":"tiered_expr","zz-output-model":"tiered_expr","zz-video-model":"tiered_expr"}`,
		"billing_setting.billing_expr": `{` +
			`"zz-tiered-model":"len <= 200000 ? tier(\"short\", p * 1.1 + c * 9) : tier(\"long\", p * 2.2 + c * 13.5)",` +
			`"zz-output-model":"tier(\"base\", c * 12)",` +
			`"zz-video-model":"tier(\"base\", u(\"seconds\") * 0.05)"}`,
		billing_setting.PublicExprOption:        `{"zz-tiered-model":"len <= 200000 ? tier(\"short\", p * 1.25 + c * 10) : tier(\"long\", p * 2.5 + c * 15)"}`,
		billing_setting.PluginBillingExprOption: `{"` + groupPricesPluginKey + `::zz-task-model":"u(\"seconds\") * 0.1"}`,
	}))
	_, err := jsplugin.DefaultRegistry.Register(`
export const meta = {
  apiVersion: 1, key: "`+groupPricesPluginKey+`", name: "Group Prices Probe", version: "1.0.0", author: {name: "Test"},
  models: ["zz-schema-model", "zz-task-model", "zz-video-model"], fetchMode: "per_task",
  usageSchema: {seconds: {type: "number", unit: "second", description: "Clip length."}},
  usageExamples: [{label: "Short clip", facts: {seconds: 5}}]
};
export function buildSubmitRequest() { return {}; }
export function parseSubmitResponse() { return {}; }
export function buildQueryRequest() { return {}; }
export function parseTaskResult() { return {}; }
`, jsplugin.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = jsplugin.DefaultRegistry.Unregister(groupPricesPluginKey) })

	abilities := make([]model.Ability, 0, 18)
	for _, name := range []string{"zz-ratio-model", "zz-request-model", "zz-tiered-model", "zz-output-model", "zz-schema-model", "zz-task-model",
		"zz-video-model", "zz-image-model", "zz-image-model#1024X1024"} {
		for _, group := range []string{"standard", "partner"} {
			abilities = append(abilities, model.Ability{Model: name, Group: group, ChannelId: 1, Enabled: true})
		}
	}
	require.NoError(t, db.Create(&abilities).Error)
	model.InvalidatePricingCache()
}

// servePricingAs answers /api/pricing for a viewer of a user group and role:
// a visitor has neither.
func servePricingAs(t *testing.T, userGroup string, role int) []byte {
	t.Helper()
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/pricing", nil)
	if userGroup != "" {
		common.SetContextKey(ctx, constant.ContextKeyUserGroup, userGroup)
	}
	if role != 0 {
		ctx.Set("role", role)
	}
	GetPricing(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)
	return recorder.Body.Bytes()
}

// pricingKeysBelowAdmin are the ratio, expression and schema fields that
// /api/pricing gives only to administrators.
var pricingKeysBelowAdmin = []string{
	"model_ratio", "completion_ratio", "cache_ratio", "create_cache_ratio", "image_ratio",
	"audio_ratio", "audio_completion_ratio", "model_price", "billing_expr", "public_expr",
	"billing_usage_schema", "billing_usage_examples",
}

// adminOnlyPricingPaths lists where in a decoded JSON value an
// administrator-only pricing key appears, at any depth.
func adminOnlyPricingPaths(value any, path string) []string {
	var found []string
	switch typed := value.(type) {
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(typed)) {
			if slices.Contains(pricingKeysBelowAdmin, key) {
				found = append(found, path+"."+key)
			}
			found = append(found, adminOnlyPricingPaths(typed[key], path+"."+key)...)
		}
	case []any:
		for i, child := range typed {
			found = append(found, adminOnlyPricingPaths(child, fmt.Sprintf("%s[%d]", path, i))...)
		}
	}
	return found
}

// A viewer below administrator gets prices, never the ratios, price levels or
// expressions behind them: no row carries them at any depth, and the response
// has no group ratios.
func TestPricingHidesRatiosBelowAdmin(t *testing.T) {
	setupGroupPricesFixture(t)

	for _, viewer := range []struct {
		name      string
		userGroup string
	}{
		{name: "visitor"},
		{name: "signed-in user of another group", userGroup: "partner"},
	} {
		t.Run(viewer.name, func(t *testing.T) {
			var response map[string]any
			role := 0
			if viewer.userGroup != "" {
				role = common.RoleCommonUser
			}
			require.NoError(t, common.Unmarshal(servePricingAs(t, viewer.userGroup, role), &response))
			require.NotEmpty(t, response["data"])
			assert.NotContains(t, response, "group_ratio")
			assert.Empty(t, adminOnlyPricingPaths(response, "$"))
		})
	}
}

// groupPricesByModel reads each row's group prices from a /api/pricing answer.
func groupPricesByModel(t *testing.T, body []byte) map[string]string {
	t.Helper()
	var response struct {
		Data []struct {
			ModelName   string            `json:"model_name"`
			GroupPrices common.RawMessage `json:"group_prices"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(body, &response))
	prices := make(map[string]string, len(response.Data))
	for _, row := range response.Data {
		prices[row.ModelName] = string(row.GroupPrices)
	}
	return prices
}

// A viewer below administrator gets each listed group's prices in USD, per 1M
// tokens or per request, with the group's ratio applied as the pricing page
// applies it, so the page shows the same digits; an expression's tiers come in
// expression order, without their names. A signed-in user's own rate for a
// group changes that group's prices only.
func TestPricingGroupPricesForViewers(t *testing.T) {
	setupGroupPricesFixture(t)

	tests := []struct {
		name      string
		userGroup string
		want      map[string]string
	}{
		{
			name: "visitor",
			want: map[string]string{
				"zz-ratio-model": `{"standard":{"input":3,"output":12,"cache_read":0.30000000000000004,"cache_write":3.75,
					"image":6,"audio_input":9,"audio_output":18}}`,
				"zz-request-model": `{"standard":{"per_request":0.04}}`,
				"zz-tiered-model": `{"standard":{"input":1.25,"output":10,"tiers":[
					{"input":1.25,"output":10,"condition":"len <= 200000","conditions":[{"var":"len","op":"<=","value":200000}]},
					{"input":2.5,"output":15}]}}`,
				"zz-output-model": `{"standard":{"output":12,"tiers":[{"output":12}]}}`,
				"zz-schema-model": `{"standard":{"input":4,"output":12}}`,
				"zz-task-model":   `{"standard":{"input":2,"output":2}}`,
				"zz-video-model": `{"standard":{"task_usage":true,"task_tiers":[
					{"unit_prices":[{"field":"seconds","price":0.05,"unit":"second","label":{"en":"Clip length."}}]}]}}`,
				"zz-image-model": `{"standard":{"per_request":0.04,"per_image":true,"image_prices":[{"key":"1024X1024","per_image":0.08}]}}`,
			},
		},
		{
			name:      "signed-in user with its own rate for a group",
			userGroup: "partner",
			want: map[string]string{
				"zz-ratio-model": `{
					"standard":{"input":2.4000000000000004,"output":9.600000000000001,"cache_read":0.24000000000000005,
						"cache_write":3.0000000000000004,"image":4.800000000000001,"audio_input":7.200000000000001,"audio_output":14.400000000000002},
					"partner":{"input":4.5,"output":18,"cache_read":0.45,"cache_write":5.625,"image":9,"audio_input":13.5,"audio_output":27}}`,
				"zz-request-model": `{"standard":{"per_request":0.032},"partner":{"per_request":0.06}}`,
				"zz-tiered-model": `{
					"standard":{"input":1,"output":8,"tiers":[
						{"input":1,"output":8,"condition":"len <= 200000","conditions":[{"var":"len","op":"<=","value":200000}]},
						{"input":2,"output":12}]},
					"partner":{"input":1.875,"output":15,"tiers":[
						{"input":1.875,"output":15,"condition":"len <= 200000","conditions":[{"var":"len","op":"<=","value":200000}]},
						{"input":3.75,"output":22.5}]}}`,
				"zz-output-model": `{"standard":{"output":9.600000000000001,"tiers":[{"output":9.600000000000001}]},"partner":{"output":18,"tiers":[{"output":18}]}}`,
				"zz-schema-model": `{"standard":{"input":3.2,"output":9.600000000000001},"partner":{"input":6,"output":18}}`,
				"zz-task-model":   `{"standard":{"input":1.6,"output":1.6},"partner":{"input":3,"output":3}}`,
				"zz-video-model": `{
					"standard":{"task_usage":true,"task_tiers":[{"unit_prices":[{"field":"seconds","price":0.04000000000000001,"unit":"second","label":{"en":"Clip length."}}]}]},
					"partner":{"task_usage":true,"task_tiers":[{"unit_prices":[{"field":"seconds","price":0.07500000000000001,"unit":"second","label":{"en":"Clip length."}}]}]}}`,
				"zz-image-model": `{"standard":{"per_request":0.032,"per_image":true,"image_prices":[{"key":"1024X1024","per_image":0.064}]},
					"partner":{"per_request":0.06,"per_image":true,"image_prices":[{"key":"1024X1024","per_image":0.12}]}}`,
			},
		},
		{
			name:      "signed-in user without its own rates",
			userGroup: "internal",
			want: map[string]string{
				"zz-request-model": `{"standard":{"per_request":0.04}}`,
				"zz-output-model":  `{"standard":{"output":12,"tiers":[{"output":12}]}}`,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			role := 0
			if tt.userGroup != "" {
				role = common.RoleCommonUser
			}
			body := servePricingAs(t, tt.userGroup, role)
			prices := groupPricesByModel(t, body)
			for name, want := range tt.want {
				require.Contains(t, prices, name)
				assert.JSONEq(t, want, prices[name], name)
			}
			assert.NotContains(t, string(body), `"short"`, "a tier's name is internal")
			assert.NotContains(t, string(body), `"long"`, "a tier's name is internal")
		})
	}
}

// An administrator's answer still holds the group ratios, each row's ratios
// and expressions, and the plugin usage schema, which a visitor does not get.
func TestPricingKeepsRatiosForAdministrators(t *testing.T) {
	setupGroupPricesFixture(t)

	type adminRow struct {
		ModelRatio         float64        `json:"model_ratio"`
		CompletionRatio    float64        `json:"completion_ratio"`
		CacheRatio         *float64       `json:"cache_ratio"`
		ModelPrice         float64        `json:"model_price"`
		BillingExpr        string         `json:"billing_expr"`
		PublicExpr         string         `json:"public_expr"`
		BillingUsageSchema map[string]any `json:"billing_usage_schema"`
		OrdinaryPricing    bool           `json:"ordinary_pricing"`
		GroupPrices        any            `json:"group_prices"`
	}
	var admin struct {
		GroupRatio map[string]float64 `json:"group_ratio"`
		Data       []struct {
			ModelName string `json:"model_name"`
			adminRow
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(servePricingAs(t, "partner", common.RoleAdminUser), &admin))
	assert.Equal(t, map[string]float64{"standard": 0.8, "partner": 1.5}, admin.GroupRatio)
	rows := make(map[string]adminRow, len(admin.Data))
	for _, row := range admin.Data {
		rows[row.ModelName] = row.adminRow
		assert.Nil(t, row.GroupPrices, "an administrator's page is drawn from ratios")
	}
	require.Contains(t, rows, "zz-ratio-model")
	assert.Equal(t, 1.5, rows["zz-ratio-model"].ModelRatio)
	assert.Equal(t, 4.0, rows["zz-ratio-model"].CompletionRatio)
	require.NotNil(t, rows["zz-ratio-model"].CacheRatio)
	assert.Equal(t, 0.1, *rows["zz-ratio-model"].CacheRatio)
	assert.Equal(t, 0.04, rows["zz-request-model"].ModelPrice)
	assert.Equal(t, `len <= 200000 ? tier("short", p * 1.1 + c * 9) : tier("long", p * 2.2 + c * 13.5)`, rows["zz-tiered-model"].BillingExpr)
	assert.Equal(t, `len <= 200000 ? tier("short", p * 1.25 + c * 10) : tier("long", p * 2.5 + c * 15)`, rows["zz-tiered-model"].PublicExpr)
	assert.Contains(t, rows["zz-schema-model"].BillingUsageSchema, "seconds")

	var visitor struct {
		Data []map[string]any `json:"data"`
	}
	require.NoError(t, common.Unmarshal(servePricingAs(t, "", 0), &visitor))
	require.NotEmpty(t, visitor.Data)
	taskBilling := make(map[string]bool, len(visitor.Data))
	for _, row := range visitor.Data {
		name, _ := row["model_name"].(string)
		assert.NotContains(t, row, "billing_usage_schema", name)
		assert.Contains(t, row, "group_prices", name)
		taskBilling[name] = row["task_billing"] == true
		// The category the schema gives the model reaches the visitor; the
		// schema does not.
		if adminRow, ok := rows[name]; ok {
			assert.Equal(t, !adminRow.OrdinaryPricing && len(adminRow.BillingUsageSchema) > 0, taskBilling[name], name)
		}
	}
	assert.True(t, taskBilling["zz-schema-model"])
	assert.False(t, taskBilling["zz-ratio-model"])
}

// A price row of a model's key that a channel lists is no model to a viewer
// below administrator: neither a row nor a place in the model order. An
// administrator's answer is unchanged.
func TestPricingListsNoModelPriceKeyAsAModel(t *testing.T) {
	setupGroupPricesFixture(t)

	var visitor struct {
		Data []struct {
			ModelName string `json:"model_name"`
		} `json:"data"`
	}
	body := servePricingAs(t, "", 0)
	require.NoError(t, common.Unmarshal(body, &visitor))
	names := make([]string, 0, len(visitor.Data))
	for _, row := range visitor.Data {
		names = append(names, row.ModelName)
	}
	assert.Contains(t, names, "zz-image-model")
	assert.NotContains(t, names, "zz-image-model#1024X1024")
	assert.NotContains(t, string(body), "zz-image-model#", "nor anywhere else in the answer, the model order included")

	var admin struct {
		Data []struct {
			ModelName string `json:"model_name"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(servePricingAs(t, "", common.RoleAdminUser), &admin))
	adminNames := make([]string, 0, len(admin.Data))
	for _, row := range admin.Data {
		adminNames = append(adminNames, row.ModelName)
	}
	assert.Contains(t, adminNames, "zz-image-model#1024X1024")
}

// A plan card names the group a plan moves its buyer to. The plans list
// carries that group's display names, the ones the pricing page uses, so the
// card need not show the group's key; a group without names carries none.
func TestSubscriptionPlansNameUpgradeGroup(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SubscriptionPlan{}))
	originalGeneral := *operation_setting.GetGeneralSetting()
	originalPayment := *operation_setting.GetPaymentSetting()
	t.Cleanup(func() {
		*operation_setting.GetGeneralSetting() = originalGeneral
		*operation_setting.GetPaymentSetting() = originalPayment
	})
	operation_setting.GetPaymentSetting().ComplianceConfirmed = true
	operation_setting.GetPaymentSetting().ComplianceTermsVersion = operation_setting.CurrentComplianceTermsVersion
	require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("general_setting"), map[string]string{
		"pricing_group_labels": `{"partner":{"en":"Partner","fr":"Partenaire"}}`,
	}))
	require.NoError(t, db.Create(&[]model.SubscriptionPlan{
		{Title: "Named group", PriceAmount: 10, Enabled: true, SortOrder: 3, UpgradeGroup: "partner"},
		{Title: "Unnamed group", PriceAmount: 10, Enabled: true, SortOrder: 2, UpgradeGroup: "internal"},
		{Title: "No group", PriceAmount: 10, Enabled: true, SortOrder: 1},
	}).Error)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/subscription/plans", nil)
	GetSubscriptionPlans(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)

	var response struct {
		Success bool `json:"success"`
		Data    []struct {
			Plan struct {
				Title string `json:"title"`
			} `json:"plan"`
			UpgradeGroupLabels map[string]string `json:"upgrade_group_labels"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)
	require.Len(t, response.Data, 3)

	labels := map[string]map[string]string{}
	for _, item := range response.Data {
		labels[item.Plan.Title] = item.UpgradeGroupLabels
	}
	assert.Equal(t, map[string]map[string]string{
		"Named group":   {"en": "Partner", "fr": "Partenaire"},
		"Unnamed group": nil,
		"No group":      nil,
	}, labels)
	assert.NotContains(t, recorder.Body.String(), `"upgrade_group_labels":null`, "a plan without names leaves the field out")
}

// With a subscription group order, the plans list tells a signed-in user which
// plans cannot be bought because the user's group ranks above the plan's, and
// says nothing of the order itself. Without one it marks no plan.
func TestSubscriptionPlansMarkPlansBelowUsersGroup(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SubscriptionPlan{}))
	originalPayment := *operation_setting.GetPaymentSetting()
	t.Cleanup(func() { *operation_setting.GetPaymentSetting() = originalPayment })
	operation_setting.GetPaymentSetting().ComplianceConfirmed = true
	operation_setting.GetPaymentSetting().ComplianceTermsVersion = operation_setting.CurrentComplianceTermsVersion
	require.NoError(t, db.Create(&[]model.SubscriptionPlan{
		{Title: "Low", PriceAmount: 10, Enabled: true, UpgradeGroup: "low"},
		{Title: "Mid", PriceAmount: 10, Enabled: true, UpgradeGroup: "mid"},
		{Title: "High", PriceAmount: 10, Enabled: true, UpgradeGroup: "high"},
		{Title: "Unranked", PriceAmount: 10, Enabled: true, UpgradeGroup: "partner"},
		{Title: "No group", PriceAmount: 10, Enabled: true},
	}).Error)

	tests := []struct {
		name  string
		order string
		group string
		want  []string
	}{
		{"the highest group", `["low","mid","high"]`, "high", []string{"Low", "Mid"}},
		{"a middle group", `["low","mid","high"]`, "mid", []string{"Low"}},
		{"the lowest group", `["low","mid","high"]`, "low", nil},
		{"a group the order does not name", `["low","mid","high"]`, "partner", nil},
		{"no order", `[]`, "high", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("payment_setting"), map[string]string{
				"subscription_group_order": tc.order,
			}))
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodGet, "/api/subscription/plans", nil)
			ctx.Set("group", tc.group)
			GetSubscriptionPlans(ctx)
			require.Equal(t, http.StatusOK, recorder.Code)

			var response struct {
				Data []struct {
					Plan struct {
						Title string `json:"title"`
					} `json:"plan"`
					IncludedInUserGroup bool `json:"included_in_user_group"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
			require.Len(t, response.Data, 5)
			var marked []string
			for _, item := range response.Data {
				if item.IncludedInUserGroup {
					marked = append(marked, item.Plan.Title)
				}
			}
			slices.Sort(marked)
			assert.Equal(t, tc.want, marked)
			assert.NotContains(t, recorder.Body.String(), `"included_in_user_group":false`, "a plan that can be bought leaves the field out")
			assert.NotContains(t, recorder.Body.String(), "subscription_group_order")
		})
	}
}
