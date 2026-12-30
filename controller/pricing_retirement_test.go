package controller

import (
	"bytes"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func servePricing(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/pricing", nil)
	GetPricing(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)
	return recorder
}

// basePricingBody renders an administrator's /api/pricing answer exactly as the
// handler wrote it before the retirement list existed.
func basePricingBody(t *testing.T) []byte {
	t.Helper()
	usableGroup := service.GetUserUsableGroups("")
	pricing := filterPricingByUsableGroups(model.GetPricing(), usableGroup)
	groupRatio := ratio_setting.GetGroupRatioCopy()
	for group := range groupRatio {
		if _, ok := usableGroup[group]; !ok {
			delete(groupRatio, group)
		}
	}
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.JSON(200, gin.H{
		"success":            true,
		"data":               pricing,
		"vendors":            model.GetVendors(),
		"group_ratio":        groupRatio,
		"usable_group":       usableGroup,
		"own_groups":         slices.Sorted(maps.Keys(usableGroup)),
		"viewer_group":       model.NewUserGroup,
		"group_labels":       map[string]map[string]string{},
		"group_notes":        map[string]map[string]string{},
		"supported_endpoint": model.GetSupportedEndpointMap(),
		"auto_groups":        service.GetUserAutoGroup(""),
		"model_order":        service.BuildModelSquareOrder(pricing),
		"pricing_version":    "a42d372ccf0b5dd13ecf71203521f9d2",
	})
	return recorder.Body.Bytes()
}

type pricingRetirementResponse struct {
	Data []struct {
		ModelName string `json:"model_name"`
	} `json:"data"`
	ModelOrder    map[string][]string   `json:"model_order"`
	RetiredModels []pricingRetiredModel `json:"retired_models"`
}

// withManualModelSquareOrder pins the model square's recommended order and
// leaves usage out of it.
func withManualModelSquareOrder(t *testing.T, models ...string) {
	t.Helper()
	original := *operation_setting.GetModelSquareSetting()
	originalDataExport := common.DataExportEnabled
	t.Cleanup(func() {
		*operation_setting.GetModelSquareSetting() = original
		common.DataExportEnabled = originalDataExport
	})
	common.DataExportEnabled = false
	*operation_setting.GetModelSquareSetting() = operation_setting.ModelSquareSetting{SortMode: "manual", SortMetric: "tokens", SortDays: 7, SortModels: models}
}

func setupPricingRetirementTest(t *testing.T) {
	t.Helper()
	withSelfUseModeEnabled(t)
	db := setupModelListControllerTestDB(t)
	// zz-priced-retired-model is a misconfiguration: retired, yet still priced.
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "default", Model: "zz-live-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-priced-retired-model", ChannelId: 1, Enabled: true},
	}).Error)
	model.InvalidatePricingCache()
	t.Cleanup(model.InvalidatePricingCache)
}

func TestGetPricingListsRetiredModelsNewestFirst(t *testing.T) {
	setupPricingRetirementTest(t)
	withManualModelSquareOrder(t, "zz-priced-retired-model", "zz-live-model")
	withRetiredModels(t, `{
		"zz-old-model": {"retired_at": "2026-03-01", "successor": "zz-live-model"},
		"zz-priced-retired-model": {"retired_at": "2026-09-30", "successor": "zz-live-model", "notice_url": "https://example.com/notice", "note": "Replaced"},
		"zz-another-model": {"retired_at": "2026-09-30", "successor": "zz-live-model"},
		"zz-last-model": {"retired_at": "2026-06-01", "notice_url": "https://example.com/last"},
		"zz-final-model": {"retired_at": "2026-06-01", "successor": ""}
	}`)

	var logs bytes.Buffer
	common.LogWriterMu.Lock()
	previousWriter := gin.DefaultWriter
	gin.DefaultWriter = &logs
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultWriter = previousWriter
		common.LogWriterMu.Unlock()
	})

	for range 2 {
		body := servePricing(t).Body.Bytes()
		var payload pricingRetirementResponse
		require.NoError(t, common.Unmarshal(body, &payload))

		names := make([]string, 0, len(payload.Data))
		for _, item := range payload.Data {
			names = append(names, item.ModelName)
		}
		assert.Contains(t, names, "zz-live-model")
		assert.NotContains(t, names, "zz-priced-retired-model", "a retired model is shown as retired, not priced")
		assert.Equal(t, []string{"zz-live-model"}, payload.ModelOrder["recommended"], "a retired model takes no place in the model square order")
		assert.Equal(t, []pricingRetiredModel{
			{ModelName: "zz-another-model", RetiredAt: "2026-09-30", Successor: "zz-live-model"},
			{ModelName: "zz-priced-retired-model", RetiredAt: "2026-09-30", Successor: "zz-live-model", NoticeURL: "https://example.com/notice", Note: "Replaced"},
			{ModelName: "zz-final-model", RetiredAt: "2026-06-01"},
			{ModelName: "zz-last-model", RetiredAt: "2026-06-01", NoticeURL: "https://example.com/last"},
			{ModelName: "zz-old-model", RetiredAt: "2026-03-01", Successor: "zz-live-model"},
		}, payload.RetiredModels)

		// A model with no successor keeps the field, as an empty string, so
		// clients read the same type for every entry.
		var raw struct {
			RetiredModels []map[string]any `json:"retired_models"`
		}
		require.NoError(t, common.Unmarshal(body, &raw))
		require.Len(t, raw.RetiredModels, 5)
		for _, entry := range raw.RetiredModels {
			successor, ok := entry["successor"]
			require.True(t, ok, entry)
			assert.IsType(t, "", successor, entry)
		}
		assert.Equal(t, "", raw.RetiredModels[2]["successor"])
		assert.Equal(t, "", raw.RetiredModels[3]["successor"])
	}
	assert.Equal(t, 1, bytes.Count(logs.Bytes(), []byte(`retired model "zz-priced-retired-model" still has live pricing`)), logs.String())

	// The admin's order preview offers only the models of the square.
	preview := modelSquareData[[]modelSquareUsage](t, GetModelSquareUsage, "/api/models/square_usage?days=7", "")
	previewNames := make([]string, 0, len(preview))
	for _, row := range preview {
		previewNames = append(previewNames, row.ModelName)
	}
	assert.Equal(t, []string{"zz-live-model"}, previewNames)
}

func TestGetPricingRetiredModelsWithShowAllGroups(t *testing.T) {
	setupPricingRetirementTest(t)
	previousRatios, err := common.Marshal(ratio_setting.GetGroupRatioCopy())
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"svip":1}`))
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(string(previousRatios)))
	})
	// svip has a group ratio but is not a group the anonymous viewer may use.
	require.NoError(t, model.DB.Create(&[]model.Ability{
		{Group: "svip", Model: "zz-svip-live-model", ChannelId: 1, Enabled: true},
		{Group: "svip", Model: "zz-svip-retired-model", ChannelId: 1, Enabled: true},
	}).Error)
	model.InvalidatePricingCache()
	withRetiredModels(t, `{
		"zz-priced-retired-model": {"retired_at": "2026-09-30", "successor": "zz-live-model"},
		"zz-svip-retired-model": {"retired_at": "2026-09-30", "successor": "zz-svip-live-model"}
	}`)
	setting := operation_setting.GetGeneralSetting()
	original := setting.PricingShowAllGroups
	t.Cleanup(func() { setting.PricingShowAllGroups = original })

	for _, showAll := range []bool{false, true} {
		setting.PricingShowAllGroups = showAll
		var payload pricingRetirementResponse
		require.NoError(t, common.Unmarshal(servePricing(t).Body.Bytes(), &payload))

		names := make([]string, 0, len(payload.Data))
		for _, item := range payload.Data {
			names = append(names, item.ModelName)
		}
		assert.Contains(t, names, "zz-live-model")
		if showAll {
			assert.Contains(t, names, "zz-svip-live-model", "the extra group's models are listed")
		} else {
			assert.NotContains(t, names, "zz-svip-live-model")
		}
		assert.NotContains(t, names, "zz-priced-retired-model")
		assert.NotContains(t, names, "zz-svip-retired-model", "a retired model is never priced, whatever the group")
		assert.Equal(t, []pricingRetiredModel{
			{ModelName: "zz-priced-retired-model", RetiredAt: "2026-09-30", Successor: "zz-live-model"},
			{ModelName: "zz-svip-retired-model", RetiredAt: "2026-09-30", Successor: "zz-svip-live-model"},
		}, payload.RetiredModels)
	}
}

func TestGetPricingUnchangedWithoutRetiredModels(t *testing.T) {
	setupPricingRetirementTest(t)
	require.Empty(t, operation_setting.GetModelRetirementsCopy())

	body := servePricingAs(t, "", common.RoleAdminUser)
	assert.Equal(t, string(basePricingBody(t)), string(body))
	assert.NotContains(t, string(body), "retired_models")
	assert.Contains(t, string(body), "zz-priced-retired-model")
	assert.NotContains(t, servePricing(t).Body.String(), "retired_models")
}
