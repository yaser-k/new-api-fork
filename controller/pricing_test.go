package controller

import (
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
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
// labels follow the listed groups, so a hidden group's label stays hidden too.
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
			wantListed: []string{"partner", "standard"},
			wantModels: []string{"partner-model", "standard-model"},
			wantLabels: []string{"partner", "standard"},
		},
		{
			name:       "signed-in user of a hidden group",
			userGroup:  "internal",
			wantOwn:    []string{"internal", "standard"},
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
				GroupLabels map[string]map[string]string `json:"group_labels"`
			}
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
			assert.Equal(t, tt.wantOwn, response.OwnGroups)
			assert.ElementsMatch(t, tt.wantListed, slices.Collect(maps.Keys(response.UsableGroup)))
			assert.ElementsMatch(t, tt.wantLabels, slices.Collect(maps.Keys(response.GroupLabels)))
			assert.Equal(t, map[string]string{"en": "Partner", "fr": "Partenaire"}, response.GroupLabels["partner"])
			models := make([]string, 0, len(response.Data))
			for _, item := range response.Data {
				models = append(models, item.ModelName)
			}
			assert.ElementsMatch(t, tt.wantModels, models)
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
