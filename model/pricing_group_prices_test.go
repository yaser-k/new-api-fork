package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
			want: `{"standard":{"task_usage":true}}`,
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
