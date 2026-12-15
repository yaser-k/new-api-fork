package billingexpr

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTaskUsageExpressionUsesFactsAndTaskQuotaConversion(t *testing.T) {
	expression := `tier("1080p", u("seconds") * (u("resolution") == "1080p" ? 0.4 : 0.2))`
	cost, trace, err := RunExprWithRequest(expression, TokenParams{}, RequestInput{Usage: map[string]any{"seconds": 10.0, "resolution": "1080p"}})
	require.NoError(t, err)
	assert.Equal(t, 4.0, cost)
	assert.Equal(t, "1080p", trace.MatchedTier)
	result, err := ComputeTieredQuotaWithRequest(&BillingSnapshot{ExprString: expression, ExprHash: ExprHashString(expression), GroupRatio: 2, QuotaPerUnit: 500000, ExprVersion: 1, TaskUsageBilling: true}, TokenParams{}, RequestInput{Usage: map[string]any{"seconds": 10.0, "resolution": "1080p"}})
	require.NoError(t, err)
	assert.Equal(t, 4_000_000, result.ActualQuotaAfterGroup)
}

// The display reader lists a canonical task price's tiers in expression order
// against the plugin's schema, as the console's task tier reader does, and
// lists nothing for any other shape.
func TestReadTaskDisplay(t *testing.T) {
	schema := map[string]TaskDisplayField{
		"seconds":    {Type: "number", Unit: "second"},
		"videos":     {Type: "number", Unit: "count"},
		"tokens":     {Type: "number", Unit: "token"},
		"resolution": {Enum: []string{"480P", "720P"}},
		"tier":       {Enum: []string{"STD", "PRO"}},
		"audio":      {Type: "boolean"},
	}
	for _, tc := range []struct {
		name       string
		expression string
		want       []TaskDisplayTier
	}{
		{
			name:       "price per second by resolution",
			expression: `u("resolution") == "480P" ? tier("480p", u("seconds") * 0.017) : tier("720p", u("seconds") * 0.034)`,
			want: []TaskDisplayTier{
				{Label: "480p", Conditions: []TaskDisplayCondition{{Field: "resolution", Value: "480P"}}, UnitPrices: map[string]float64{"seconds": 0.017}},
				{Label: "720p", UnitPrices: map[string]float64{"seconds": 0.034}},
			},
		},
		{
			name:       "price per video by tier and option",
			expression: `u("tier") == "PRO" && u("audio") == true ? tier("pro+audio", u("videos") * 0.5) : tier("std", u("videos") * 0.25)`,
			want: []TaskDisplayTier{
				{Label: "pro+audio", Conditions: []TaskDisplayCondition{{Field: "tier", Value: "PRO"}, {Field: "audio", Value: "true"}}, UnitPrices: map[string]float64{"videos": 0.5}},
				{Label: "std", UnitPrices: map[string]float64{"videos": 0.25}},
			},
		},
		{
			name:       "constant with a token quantity per 1M tokens",
			expression: `tier("base", 0.1 + u("seconds") * 0.4 + u("tokens") * 9.8 / 1000000)`,
			want:       []TaskDisplayTier{{Label: "base", Constant: 0.1, UnitPrices: map[string]float64{"seconds": 0.4, "tokens": 9.8}}},
		},
		{
			name:       "request multiplier read apart",
			expression: `tier("base", u("seconds") * 0.4) * (param("mode") == "fast" ? 2 : 1)`,
			want:       []TaskDisplayTier{{Label: "base", UnitPrices: map[string]float64{"seconds": 0.4}}},
		},
		{
			name:       "branches no request selects are skipped",
			expression: `u("resolution") == "1080P" ? tier("1080p", u("seconds") * 0.1) : u("resolution") == "480P" ? tier("a", u("seconds") * 0.02) : u("resolution") == "480P" && u("tier") == "PRO" ? tier("b", u("seconds") * 0.03) : tier("rest", u("seconds") * 0.05)`,
			want: []TaskDisplayTier{
				{Label: "a", Conditions: []TaskDisplayCondition{{Field: "resolution", Value: "480P"}}, UnitPrices: map[string]float64{"seconds": 0.02}},
				{Label: "rest", UnitPrices: map[string]float64{"seconds": 0.05}},
			},
		},
		{name: "price inside a conditional", expression: `tier("base", u("seconds") * (u("resolution") == "720P" ? 0.4 : 0.2))`},
		{name: "token quantity without the 1M scale", expression: `tier("base", u("tokens") * 9.8)`},
		{name: "numeric condition", expression: `u("seconds") > 5 ? tier("long", u("seconds") * 0.2) : tier("short", u("seconds") * 0.1)`},
		{name: "only undeclared quantities", expression: `tier("base", u("frames") * 0.1)`},
		{name: "chat token price", expression: `tier("base", p * 2 + c * 8)`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, ReadTaskDisplay(tc.expression, schema))
		})
	}
	assert.Nil(t, ReadTaskDisplay(`tier("base", u("seconds") * 0.4)`, nil), "a price without a schema has no tiers")
}
