package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// syncVideoUsageSchema is a video plugin's usage schema: seconds and videos
// to price, and the resolution, mode and option a price can depend on.
var syncVideoUsageSchema = map[string]jsplugin.UsageFieldSchema{
	"seconds": {Type: "number", Unit: "second", Description: jsplugin.LocalizedText{"en": "Video generation unit price", "zh": "视频生成单价"}},
	"videos": {Type: "number", Unit: "count", Description: jsplugin.LocalizedText{"en": "Per-video generation unit price"},
		UnitLabel: jsplugin.LocalizedText{"en": "video"}},
	"resolution": {Enum: []string{"NONE", "480P", "720P"}, Description: jsplugin.LocalizedText{"en": "Output video resolution"}},
	"tier": {Enum: []string{"NONE", "STD", "PRO"}, Description: jsplugin.LocalizedText{"en": "Generation mode"},
		EnumLabels: map[string]jsplugin.LocalizedText{"PRO": {"en": "Pro"}}},
	"modifier": {Enum: []string{"NONE", "AUDIO", "JOB"}},
}

func groupPricesJSON(t *testing.T, row GroupPricing) string {
	t.Helper()
	encoded, err := common.Marshal(row.GroupPrices)
	require.NoError(t, err)
	return string(encoded)
}

// Each listed group is priced at its ratio, or at 1 without one, the "all"
// group included; the card heads with the viewer's group of lowest ratio.
func TestGroupPricingRatiosAndHeadline(t *testing.T) {
	cacheRatio := 0.5
	shared := []Pricing{{ModelName: "ratio-model", ModelRatio: 1, CompletionRatio: 3, CacheRatio: &cacheRatio,
		EnableGroup: []string{"partner", "standard", "all", "internal"}}}
	rows := GroupPricingFor(shared, map[string]float64{"standard": 1, "partner": 0.5, "internal": 0.25}, []string{"standard", "partner"}, "", time.Now())
	require.Len(t, rows, 1)
	assert.JSONEq(t, `{
		"partner":{"input":1,"output":3,"cache_read":0.5},
		"standard":{"input":2,"output":6,"cache_read":1},
		"all":{"input":2,"output":6,"cache_read":1},
		"internal":{"input":0.5,"output":1.5,"cache_read":0.25}}`, groupPricesJSON(t, rows[0]))
	assert.Equal(t, "partner", rows[0].HeadlineGroup, "the viewer's own group of lowest ratio, not a cheaper group it may not use")
	assert.Equal(t, 1.0, shared[0].ModelRatio, "the shared pricing is not changed")

	for _, tc := range []struct {
		name       string
		groups     []string
		own        []string
		groupRatio map[string]float64
		want       string
	}{
		{"none of the viewer's groups", []string{"partner", "internal"}, []string{"standard"}, map[string]float64{"partner": 2, "internal": 1.5}, "internal"},
		{"a group without a ratio is not the headline", []string{"standard", "partner"}, []string{"standard", "partner"}, map[string]float64{"partner": 2}, "partner"},
		{"no group has a ratio", []string{"standard", "partner"}, nil, map[string]float64{}, "standard"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := GroupPricingFor([]Pricing{{ModelName: "m", ModelRatio: 1, EnableGroup: tc.groups}}, tc.groupRatio, tc.own, "", time.Now())[0]
			assert.Equal(t, tc.want, row.HeadlineGroup)
		})
	}
}

// An expression row lists its tiers; the card heads with the first tier, the
// first in effect now with time tiers, or the first token and request tiers
// together. Rows the page cannot price show no price.
func TestGroupPricingExpressionHeadlines(t *testing.T) {
	night := time.Date(2026, 1, 5, 23, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		row  Pricing
		want string
	}{
		{
			name: "tiers by time of day",
			row: Pricing{BillingMode: "tiered_expr",
				BillingExpr: `hour("UTC") < 22 ? tier("day", p * 2 + c * 8) : tier("night", p * 1 + c * 4)`},
			want: `{"standard":{"input":2,"output":8,"tiers":[
				{"input":4,"output":16,"condition":"(hour(\"UTC\") < 22)","time_conditions":[{"condition":"hour(\"UTC\") < 22","matches":true}]},
				{"input":2,"output":8,"condition":"!(hour(\"UTC\") < 22)","time_conditions":[{"condition":"hour(\"UTC\") < 22","matches":false}]}]}}`,
		},
		{
			name: "token and request tiers",
			row: Pricing{BillingMode: "tiered_expr",
				BillingExpr: `len <= 1000 ? tier("short", fixed(0.01)) : tier("long", p * 2 + c * 8)`},
			want: `{"standard":{"input":4,"output":16,"per_request":0.02,"tiers":[
				{"per_request":0.02,"condition":"len <= 1000","conditions":[{"var":"len","op":"<=","value":1000}]},
				{"input":4,"output":16}]}}`,
		},
		{
			name: "price per image with a request multiplier",
			row: Pricing{BillingMode: "tiered_expr",
				BillingExpr: `image_count * tier("base", fixed(0.04)) * (param("quality") == "hd" ? 2 : 1)`},
			want: `{"standard":{"per_request":0.08,"per_image":true,"tiers":[{"per_request":0.08,"per_image":true}],
				"request_rules":[{"condition":"param(\"quality\") == \"hd\"","multiplier":2}]}}`,
		},
		{
			name: "expression the page cannot list",
			row:  Pricing{BillingMode: "tiered_expr", BillingExpr: `tier("base", max(p * 2, 1000))`},
			want: `{"standard":{"special":true}}`,
		},
		{
			name: "price by plugin task usage",
			row: Pricing{BillingMode: "tiered_expr", BillingExpr: `tier("base", u("seconds") * 0.1)`,
				BillingUsageSchema: map[string]jsplugin.UsageFieldSchema{"seconds": {Type: "number", Unit: "second"}}},
			want: `{"standard":{"task_usage":true,"task_tiers":[{"unit_prices":[{"field":"seconds","price":0.2,"unit":"second"}]}]}}`,
		},
		{
			name: "price per second by resolution, labelled by the plugin",
			row: Pricing{BillingMode: "tiered_expr",
				BillingExpr: `(u("resolution") == "480P" ? tier("480p", u("seconds") * 0.017) : tier("720p", u("seconds") * 0.034)) * (param("audio") == true ? 1.5 : 1)`,
				BillingUsageSchema: syncVideoUsageSchema},
			want: `{"standard":{"task_usage":true,"task_tiers":[
				{"conditions":[{"field":"resolution","value":"480P","field_label":{"en":"Output video resolution"}}],
				 "unit_prices":[{"field":"seconds","price":0.034,"unit":"second","label":{"en":"Video generation unit price","zh":"视频生成单价"}}]},
				{"unit_prices":[{"field":"seconds","price":0.068,"unit":"second","label":{"en":"Video generation unit price","zh":"视频生成单价"}}]}],
				"request_rules":[{"condition":"param(\"audio\") == true","multiplier":1.5}]}}`,
		},
		{
			name: "price per video by mode, through the one plugin that prices the model",
			row: Pricing{BillingPluginVariants: []PricingPluginVariant{{PluginKey: "a", BillingMode: "tiered_expr",
				BillingExpr:        `u("tier") == "PRO" && u("modifier") == "JOB" ? tier("pro+job", u("videos") * 0.5) : tier("std+job", u("videos") * 0.25)`,
				BillingUsageSchema: syncVideoUsageSchema}}},
			want: `{"standard":{"task_usage":true,"task_tiers":[
				{"conditions":[{"field":"tier","value":"PRO","field_label":{"en":"Generation mode"},"value_label":{"en":"Pro"}},
				               {"field":"modifier","value":"JOB"}],
				 "unit_prices":[{"field":"videos","price":1,"unit":"count","label":{"en":"Per-video generation unit price"},"unit_label":{"en":"video"}}]},
				{"unit_prices":[{"field":"videos","price":0.5,"unit":"count","label":{"en":"Per-video generation unit price"},"unit_label":{"en":"video"}}]}]}}`,
		},
		{
			name: "plugin task price the page cannot list",
			row: Pricing{BillingMode: "tiered_expr", BillingExpr: `tier("base", u("seconds") * (u("resolution") == "720P" ? 0.4 : 0.2))`,
				BillingUsageSchema: syncVideoUsageSchema},
			want: `{"standard":{"task_usage":true}}`,
		},
		{
			name: "per-call price of an image model",
			row: Pricing{QuotaType: 1, ModelPrice: 0.02,
				SupportedEndpointTypes: []constant.EndpointType{constant.EndpointTypeImageGeneration}},
			want: `{"standard":{"per_request":0.04,"per_image":true}}`,
		},
		{
			name: "per-call price of a chat model",
			row: Pricing{QuotaType: 1, ModelPrice: 0.02,
				SupportedEndpointTypes: []constant.EndpointType{constant.EndpointTypeOpenAI, constant.EndpointTypeImageGeneration}},
			want: `{"standard":{"per_request":0.04}}`,
		},
		{
			name: "plugin task prices beside a per-call price",
			row: Pricing{QuotaType: 1, ModelPrice: 0.5, BillingPluginVariants: []PricingPluginVariant{
				{PluginKey: "a", BillingMode: "tiered_expr", BillingExpr: `u("seconds") * 0.1`},
				{PluginKey: "b", BillingMode: "ratio"}}},
			want: `{"standard":{"per_request":1,"task_usage":true}}`,
		},
		{
			name: "plugin variants beside the price ordinary requests pay",
			row: Pricing{ModelRatio: 1, CompletionRatio: 2, OrdinaryPricing: true, BillingPluginVariants: []PricingPluginVariant{
				{PluginKey: "a", BillingMode: "tiered_expr", BillingExpr: `u("seconds") * 0.1`}}},
			want: `{"standard":{"input":4,"output":8}}`,
		},
		{
			name: "plugin variants without a price",
			row: Pricing{BillingPluginVariants: []PricingPluginVariant{
				{PluginKey: "a", BillingMode: "tiered_expr"}}},
			want: `{"standard":{}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.row.ModelName = "m"
			tc.row.EnableGroup = []string{"standard"}
			rows := GroupPricingFor([]Pricing{tc.row}, map[string]float64{"standard": 2}, []string{"standard"}, "", night)
			require.Len(t, rows, 1)
			assert.JSONEq(t, tc.want, groupPricesJSON(t, rows[0]))
		})
	}
}

// A model priced per image lists its keyed prices beside its own price, each
// at the group's ratio: keys whose parts are sorted as billing sorts them,
// surcharges over a size, and the edits route's prices.
func TestGroupPricingKeyedImagePrices(t *testing.T) {
	saved := ratio_setting.ModelPrice2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(saved)) })
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{
		"image-model":0.04,
		"image-model#HIGH+1024X1024":0.17,
		"image-model#1024X1024":0.06,
		"image-model#FAST":0.05,
		"image-model#OVER_2610000PX":0.01,
		"image-model#EDITS":0.05,
		"image-model#EDITS#1024X1024":0.07,
		"other-model#1024X1024":0.5}`))

	rows := GroupPricingFor([]Pricing{
		{ModelName: "image-model", QuotaType: 1, ModelPrice: 0.04, EnableGroup: []string{"standard"}},
		{ModelName: "token-model", ModelRatio: 1, EnableGroup: []string{"standard"}},
	}, map[string]float64{"standard": 0.5}, []string{"standard"}, "", time.Now())
	require.Len(t, rows, 2)
	assert.JSONEq(t, `{"standard":{"per_request":0.02,"per_image":true,"image_prices":[
		{"key":"1024X1024","per_image":0.03},
		{"key":"1024X1024+HIGH","per_image":0.085},
		{"key":"FAST","per_image":0.025},
		{"over_pixels":2610000,"per_image":0.005},
		{"edits":true,"per_image":0.025},
		{"key":"1024X1024","edits":true,"per_image":0.035}]}}`, groupPricesJSON(t, rows[0]))
	assert.JSONEq(t, `{"standard":{"input":1,"output":0}}`, groupPricesJSON(t, rows[1]), "another model's keys are not its own")
}
