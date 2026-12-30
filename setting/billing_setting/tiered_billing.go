package billing_setting

import (
	"fmt"
	"maps"
	"math"
	"regexp"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/samber/lo"
)

const (
	BillingModeRatio        = "ratio"
	BillingModeTieredExpr   = "tiered_expr"
	BillingModeField        = "billing_mode"
	BillingExprField        = "billing_expr"
	PluginBillingExprOption = "billing_setting.plugin_billing_expr"
	PublicExprOption        = "billing_setting.public_expr"
	// ImagePriceMembersOption names, per model, the request member that
	// selects an image price key part the gateway has no rule of its own for:
	// {"<model>":{"FAST":"<member>=<value>"}}. See GetImagePriceMembers.
	ImagePriceMembersOption = "billing_setting.image_price_members"
	maxTaskExprSmokeTests   = 64
)

// BillingSetting is managed by config.GlobalConfig.Register.
// DB keys: billing_setting.billing_mode, billing_setting.billing_expr,
// billing_setting.plugin_billing_expr, billing_setting.public_expr,
// billing_setting.image_price_members
//
// PublicExpr maps a model to the price shown in place of its billing
// expression to everyone who is not an administrator. Billing never reads it.
type BillingSetting struct {
	BillingMode       map[string]string            `json:"billing_mode"`
	BillingExpr       map[string]string            `json:"billing_expr"`
	PluginBillingExpr map[string]string            `json:"plugin_billing_expr"`
	PublicExpr        map[string]string            `json:"public_expr"`
	ImagePriceMembers map[string]map[string]string `json:"image_price_members"`
}

var billingSetting = BillingSetting{
	BillingMode:       make(map[string]string),
	BillingExpr:       make(map[string]string),
	PluginBillingExpr: make(map[string]string),
	PublicExpr:        make(map[string]string),
	ImagePriceMembers: make(map[string]map[string]string),
}

func init() {
	config.GlobalConfig.Register("billing_setting", &billingSetting)
}

// ---------------------------------------------------------------------------
// Read accessors (hot path, must be fast)
// ---------------------------------------------------------------------------

func GetBillingMode(model string) string {
	if mode, ok := billingSetting.BillingMode[model]; ok {
		return mode
	}
	if _, ok := builtinBillingExpr[model]; ok {
		// Existing administrator-configured legacy prices take precedence over
		// a newly introduced built-in expression unless a mode was explicit.
		if ratio_setting.HasConfiguredModelRatio(model) {
			return BillingModeRatio
		}
		if _, configured := ratio_setting.GetModelPrice(model, false); configured {
			return BillingModeRatio
		}
		return BillingModeTieredExpr
	}
	return BillingModeRatio
}

func GetBillingExpr(model string) (string, bool) {
	if expr, ok := billingSetting.BillingExpr[model]; ok {
		return expr, true
	}
	if GetBillingMode(model) == BillingModeTieredExpr {
		expr, ok := builtinBillingExpr[model]
		return expr, ok
	}
	return "", false
}

// GetPublicExpr returns the expression shown in place of a model's billing
// expression to everyone who is not an administrator. Billing never reads it.
func GetPublicExpr(model string) (string, bool) {
	expression, ok := billingSetting.PublicExpr[model]
	return expression, ok && strings.TrimSpace(expression) != ""
}

func GetBuiltinBillingExpr(model string) (string, bool) {
	expression, ok := builtinBillingExpr[model]
	return expression, ok
}

func PluginBillingExprKey(pluginKey, model string) string {
	return pluginKey + "::" + model
}

func SplitPluginBillingExprKey(key string) (plugin, model string, ok bool) {
	plugin, model, ok = strings.Cut(key, "::")
	if !ok || !jsplugin.ValidPluginKey(plugin) || strings.TrimSpace(model) == "" {
		return "", "", false
	}
	return plugin, model, true
}

// ImagePriceMember is the request member, and its value, that selects one
// image price key part.
type ImagePriceMember struct {
	Member, Value string
}

// imagePriceKeyPart is the spelling of an image price key part: upper case
// letters, digits, "_" and ".".
var imagePriceKeyPart = regexp.MustCompile(`^[A-Z0-9_.]+$`)

// GetImagePriceMembers returns, for model, the request member that selects
// each image price key part listed in ImagePriceMembersOption. A part is
// selected when the request sends the member with the value, letter case
// aside.
func GetImagePriceMembers(model string) map[string]ImagePriceMember {
	configured := billingSetting.ImagePriceMembers[model]
	if len(configured) == 0 {
		return nil
	}
	members := make(map[string]ImagePriceMember, len(configured))
	for part, spec := range configured {
		member, value, _ := strings.Cut(spec, "=")
		members[part] = ImagePriceMember{Member: strings.TrimSpace(member), Value: strings.TrimSpace(value)}
	}
	return members
}

// ValidateImagePriceMembers checks a value of ImagePriceMembersOption: every
// model maps upper-case key parts to "<member>=<value>", both non-empty.
func ValidateImagePriceMembers(value string) error {
	var configured map[string]map[string]string
	if err := common.UnmarshalJsonStr(value, &configured); err != nil {
		return fmt.Errorf("%s must be an object of models: %w", ImagePriceMembersOption, err)
	}
	for model, parts := range configured {
		if strings.TrimSpace(model) == "" {
			return fmt.Errorf("%s has an empty model name", ImagePriceMembersOption)
		}
		for part, spec := range parts {
			if !imagePriceKeyPart.MatchString(part) {
				return fmt.Errorf("%s: model %s: key part %q must be upper case letters, digits, _ or .", ImagePriceMembersOption, model, part)
			}
			member, value, found := strings.Cut(spec, "=")
			if !found || strings.TrimSpace(member) == "" || strings.TrimSpace(value) == "" {
				return fmt.Errorf("%s: model %s: key part %s must name <member>=<value>, not %q", ImagePriceMembersOption, model, part, spec)
			}
		}
	}
	return nil
}

func GetPluginBillingExprCopy() map[string]string {
	return maps.Clone(billingSetting.PluginBillingExpr)
}

func GetPluginBillingExpr(pluginKey, model string) (string, bool) {
	expression, ok := billingSetting.PluginBillingExpr[PluginBillingExprKey(pluginKey, model)]
	return expression, ok
}

// ResolveTaskBillingExpr selects the executing plugin's override before the
// model expression, retaining the model alias fallback and explicit modes.
// overridden reports that the expression is the plugin's own price.
func ResolveTaskBillingExpr(pluginKey, model, mappedModel string) (expression string, overridden, ok bool) {
	if pluginKey != "" {
		if expr, found := GetPluginBillingExpr(pluginKey, model); found {
			return expr, true, true
		}
		if mappedModel != "" && mappedModel != model {
			if expr, found := GetPluginBillingExpr(pluginKey, mappedModel); found {
				return expr, true, true
			}
		}
	}
	if GetBillingMode(model) == BillingModeTieredExpr {
		expression, ok = GetBillingExpr(model)
		return expression, false, ok
	}
	if mappedModel != "" && mappedModel != model && GetBillingMode(mappedModel) == BillingModeTieredExpr {
		expression, ok = GetBillingExpr(mappedModel)
		return expression, false, ok && strings.TrimSpace(expression) != ""
	}
	return "", false, false
}

// TaskExprCompatible checks the schema contract even for usage references in
// branches that the current request would not evaluate. Chat request
// quantities never price a task: tasks have none, so token counts would read 0
// and image_count 1.
func TaskExprCompatible(expression string, schema map[string]jsplugin.UsageFieldSchema) bool {
	if strings.TrimSpace(expression) == "" {
		return false
	}
	if _, err := billingexpr.CompileFromCache(expression); err != nil {
		return false
	}
	for key := range billingexpr.UsedUsageKeys(expression) {
		if _, exists := schema[key]; !exists {
			return false
		}
	}
	return !billingexpr.UsesFixedPricing(expression) && !billingexpr.UsesChatQuantities(expression)
}

// TaskPriceExpr reports whether expression can be a plugin's task price. An
// expression reading chat request quantities cannot. A plugin's own price
// always is one; a model-level expression without u() is the chat price of a
// model the plugin also relays, so that plugin's tasks need their own price.
func TaskPriceExpr(expression string, overridden, relaysModel bool) bool {
	if billingexpr.UsesChatQuantities(expression) {
		return false
	}
	return overridden || !relaysModel || billingexpr.UsedVars(expression)["u"]
}

func GetBuiltinBillingExprCopy() map[string]string {
	return lo.Assign(builtinBillingExpr)
}

func GetBillingModeCopy() map[string]string {
	modes := lo.Assign(billingSetting.BillingMode)
	for model := range builtinBillingExpr {
		if _, configured := modes[model]; !configured && GetBillingMode(model) == BillingModeTieredExpr {
			modes[model] = BillingModeTieredExpr
		}
	}
	return modes
}

func GetBillingExprCopy() map[string]string {
	expressions := lo.Assign(billingSetting.BillingExpr)
	for model := range builtinBillingExpr {
		if _, configured := expressions[model]; configured {
			continue
		}
		if expression, ok := GetBillingExpr(model); ok {
			expressions[model] = expression
		}
	}
	return expressions
}

func GetPricingSyncData(base map[string]any) map[string]any {
	return pricingSyncData(base, GetBillingExprCopy())
}

// GetPublicPricingSyncData is the pricing sync data as the public sees it: a
// model's public price expression stands in for its billing expression.
func GetPublicPricingSyncData(base map[string]any) map[string]any {
	expressions := GetBillingExprCopy()
	for model := range expressions {
		if expression, ok := GetPublicExpr(model); ok {
			expressions[model] = expression
		}
	}
	return pricingSyncData(base, expressions)
}

func pricingSyncData(base map[string]any, expressions map[string]string) map[string]any {
	extra := make(map[string]any, 2)
	if modes := GetBillingModeCopy(); len(modes) > 0 {
		extra[BillingModeField] = modes
	}
	if len(expressions) > 0 {
		extra[BillingExprField] = expressions
	}
	return lo.Assign(base, extra)
}

// ---------------------------------------------------------------------------
// Smoke test (called externally for validation before save)
// ---------------------------------------------------------------------------

func SmokeTestExpr(exprStr string) error {
	return smokeTestExpr(exprStr)
}

func smokeTestExpr(exprStr string) error {
	if _, err := billingexpr.CompileFromCache(exprStr); err != nil {
		return err
	}
	usageKeys := billingexpr.UsedUsageKeys(exprStr)
	if len(usageKeys) > 0 {
		sortedKeys := make([]string, 0, len(usageKeys))
		for key := range usageKeys {
			sortedKeys = append(sortedKeys, key)
		}
		sort.Strings(sortedKeys)
		return fmt.Errorf("expression references usage keys %v but the model has no task plugin usage schema", sortedKeys)
	}

	vectors := []billingexpr.TokenParams{
		{P: 0, C: 0, Len: 0},
		{P: 1000, C: 1000, Len: 1000},
		{P: 100000, C: 100000, Len: 100000},
		{P: 1000000, C: 1000000, Len: 1000000},
		{P: 300, C: 100, Len: 1000, CR: 100, Img: 400, ImgCR: 200},
		{P: 800, C: 50, Len: 1000, AI: 200, AO: 50},
		{Len: math.MaxInt32, ImgCR: math.MaxInt32},
		// Input video seconds stay outside p, c and len; a term priced on them
		// alone must not turn a request into a credit.
		{C: 1000, VidSec: 7200},
		{VidSec: math.MaxInt32},
	}

	for _, v := range vectors {
		for _, request := range billingExprSmokeRequests() {
			result, _, err := billingexpr.RunExprWithRequest(exprStr, v, request)
			if err != nil {
				return fmt.Errorf("vector {p=%g, c=%g}: run failed: %w", v.P, v.C, err)
			}
			if math.IsNaN(result) || math.IsInf(result, 0) || result < 0 {
				return fmt.Errorf("vector {p=%g, c=%g}: result must be finite and non-negative, got %f", v.P, v.C, result)
			}
		}
	}
	return nil
}

// SmokeTestTaskExpr validates a task usage expression against the usage facts
// declared by its plugin. Literal u() keys must be declared; dynamic calls are
// still exercised by the generated runtime vectors when possible.
func SmokeTestTaskExpr(exprStr string, schema map[string]jsplugin.UsageFieldSchema) error {
	if _, err := billingexpr.CompileFromCache(exprStr); err != nil {
		return err
	}
	if billingexpr.UsesFixedPricing(exprStr) {
		return fmt.Errorf("fixed pricing is not supported for task usage expressions")
	}
	if billingexpr.UsesChatQuantities(exprStr) {
		return fmt.Errorf("task usage expressions cannot read chat request quantities such as token counts or image_count")
	}
	for key := range billingexpr.UsedUsageKeys(exprStr) {
		if _, declared := schema[key]; !declared {
			return fmt.Errorf("usage key %q is not declared by the task plugin", key)
		}
	}

	for _, usage := range taskUsageSmokeVectors(schema) {
		for _, request := range billingExprSmokeRequests() {
			request.Usage = usage
			result, _, err := billingexpr.RunExprWithRequest(exprStr, billingexpr.TokenParams{}, request)
			if err != nil {
				return fmt.Errorf("usage vector %v: run failed: %w", usage, err)
			}
			if math.IsNaN(result) || math.IsInf(result, 0) || result < 0 {
				return fmt.Errorf("usage vector %v: result must be finite and non-negative, got %f", usage, result)
			}
		}
	}
	return nil
}

type usageSmokeDimension struct {
	name   string
	values []any
}

func taskUsageSmokeVectors(schema map[string]jsplugin.UsageFieldSchema) []map[string]any {
	names := make([]string, 0, len(schema))
	for name := range schema {
		names = append(names, name)
	}
	sort.Strings(names)

	dimensions := make([]usageSmokeDimension, 0, len(names))
	for _, name := range names {
		field := schema[name]
		if len(field.Enum) > 0 {
			values := make([]any, len(field.Enum))
			for index, value := range field.Enum {
				values[index] = value
			}
			dimensions = append(dimensions, usageSmokeDimension{name: name, values: values})
			continue
		}
		if field.Type == "boolean" {
			dimensions = append(dimensions, usageSmokeDimension{name: name, values: []any{false, true}})
			continue
		}
		limit := relaycommon.MaxTaskDurationSeconds
		if field.Unit == "count" {
			limit = dto.MaxImageN
		}
		if field.Unit == "token" || field.Unit == "credit" {
			limit = common.MaxQuota
		}
		dimensions = append(dimensions, usageSmokeDimension{
			name:   name,
			values: []any{float64(0), float64(1), float64(limit)},
		})
	}

	if usageSmokeCombinationCount(dimensions, maxTaskExprSmokeTests) > maxTaskExprSmokeTests {
		for index := range dimensions {
			field := schema[dimensions[index].name]
			if len(field.Enum) <= 2 {
				continue
			}
			dimensions[index].values = []any{field.Enum[0], field.Enum[len(field.Enum)-1]}
		}
	}

	vectors := make([]map[string]any, 0, maxTaskExprSmokeTests)
	var appendVectors func(int, map[string]any)
	appendVectors = func(index int, current map[string]any) {
		if len(vectors) >= maxTaskExprSmokeTests {
			return
		}
		if index == len(dimensions) {
			vector := make(map[string]any, len(current))
			maps.Copy(vector, current)
			vectors = append(vectors, vector)
			return
		}
		for _, value := range dimensions[index].values {
			current[dimensions[index].name] = value
			appendVectors(index+1, current)
		}
		delete(current, dimensions[index].name)
	}
	appendVectors(0, make(map[string]any, len(dimensions)))

	combinationCount := usageSmokeCombinationCount(dimensions, maxTaskExprSmokeTests)
	if combinationCount > maxTaskExprSmokeTests && len(vectors) > 0 {
		last := make(map[string]any, len(dimensions))
		for _, dimension := range dimensions {
			last[dimension.name] = dimension.values[len(dimension.values)-1]
		}
		vectors[len(vectors)-1] = last
	}
	return vectors
}

func usageSmokeCombinationCount(dimensions []usageSmokeDimension, stopAfter int) int {
	count := 1
	for _, dimension := range dimensions {
		if len(dimension.values) == 0 {
			return 0
		}
		if count > stopAfter/len(dimension.values) {
			return stopAfter + 1
		}
		count *= len(dimension.values)
	}
	return count
}

func billingExprSmokeRequests() []billingexpr.RequestInput {
	return []billingexpr.RequestInput{
		{},
		{
			Headers: map[string]string{
				"anthropic-beta": "fast-mode-2026-02-01",
			},
			Body: []byte(`{"service_tier":"fast","stream_options":{"include_usage":true},"messages":[1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21]}`),
		},
	}
}
