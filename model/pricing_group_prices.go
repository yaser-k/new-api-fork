package model

import (
	"cmp"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

// PricingPrices are prices in USD before currency and recharge conversion:
// token prices per 1M tokens, PerRequest per request. A price the pricing page
// does not show is absent; an explicit zero price is kept.
type PricingPrices struct {
	Input          *float64 `json:"input,omitempty"`
	Output         *float64 `json:"output,omitempty"`
	CacheRead      *float64 `json:"cache_read,omitempty"`
	CacheWrite     *float64 `json:"cache_write,omitempty"`
	CacheWrite1h   *float64 `json:"cache_write_1h,omitempty"`
	CacheWrite12h  *float64 `json:"cache_write_12h,omitempty"`
	Image          *float64 `json:"image,omitempty"`
	ImageCacheRead *float64 `json:"image_cache_read,omitempty"`
	ImageOutput    *float64 `json:"image_output,omitempty"`
	AudioInput     *float64 `json:"audio_input,omitempty"`
	AudioOutput    *float64 `json:"audio_output,omitempty"`
	PerRequest     *float64 `json:"per_request,omitempty"`
	// PerImage marks a PerRequest price charged for each generated image.
	PerImage bool `json:"per_image,omitempty"`
}

// PricingTierCondition compares a token count with a value: var is p (input
// tokens), c (output tokens) or len (input length).
type PricingTierCondition struct {
	Var   string  `json:"var"`
	Op    string  `json:"op"`
	Value float64 `json:"value"`
}

// PricingTimeCondition is a condition on the time of the request; the tier
// applies when it evaluates to Matches.
type PricingTimeCondition struct {
	Condition string `json:"condition"`
	Matches   bool   `json:"matches"`
}

// PricingGroupTier is one tier of an expression price. Condition is the text
// the pricing page describes it by, empty for the tier of every other request.
type PricingGroupTier struct {
	PricingPrices
	Condition      string                 `json:"condition,omitempty"`
	Conditions     []PricingTierCondition `json:"conditions,omitempty"`
	TimeConditions []PricingTimeCondition `json:"time_conditions,omitempty"`
}

// PricingRequestRule multiplies the price of a request that meets Condition.
type PricingRequestRule struct {
	Condition  string  `json:"condition"`
	Multiplier float64 `json:"multiplier"`
}

// PricingTaskCondition selects a task tier: the usage field has Value, an
// enum value or, for a boolean field, "true" or "false". The labels are those
// the plugin gives the field and the value.
type PricingTaskCondition struct {
	Field      string                 `json:"field"`
	Value      string                 `json:"value"`
	Boolean    bool                   `json:"boolean,omitempty"`
	FieldLabel jsplugin.LocalizedText `json:"field_label,omitempty"`
	ValueLabel jsplugin.LocalizedText `json:"value_label,omitempty"`
}

// PricingTaskUnitPrice is a task tier's price per unit of a usage quantity,
// per 1M tokens for a token quantity. Unit is the quantity's unit (second,
// count, token or credit); the labels are those the plugin gives its price
// and, for a count, its unit.
type PricingTaskUnitPrice struct {
	Field     string                 `json:"field"`
	Price     float64                `json:"price"`
	Unit      string                 `json:"unit"`
	Label     jsplugin.LocalizedText `json:"label,omitempty"`
	UnitLabel jsplugin.LocalizedText `json:"unit_label,omitempty"`
}

// PricingTaskTier is one tier of a price by plugin task usage: the usage
// values that select it, all of which must hold, a price per task and a price
// per unit of each usage quantity it bills, by field name. A tier without
// conditions prices every other task.
type PricingTaskTier struct {
	Conditions []PricingTaskCondition `json:"conditions,omitempty"`
	Constant   float64                `json:"constant,omitempty"`
	UnitPrices []PricingTaskUnitPrice `json:"unit_prices"`
}

// PricingImagePrice is a keyed price of a model priced per image (see
// resolveImageKeyPrice in relay/image_handler.go): the price of each image of
// a request that selects Key, whose parts are joined by "+" (a size such as
// 1024X1024 or 2K, a quality, a style or an option such as FAST), or, with
// OverPixels, the amount added to the price of each image of more than that
// many pixels. Edits marks a price of the edits route; the entry of that route
// without a key is its price for a request that selects none.
type PricingImagePrice struct {
	Key        string  `json:"key,omitempty"`
	OverPixels int64   `json:"over_pixels,omitempty"`
	Edits      bool    `json:"edits,omitempty"`
	PerImage   float64 `json:"per_image"`
}

// PricingGroupPrice is a model's price in one group, with the group's ratio
// applied. The embedded prices are the ones the model card heads with: for an
// expression price, those of its first tier, or of its first tier in effect
// now when tiers depend on the time; with tiers priced per token and per
// request, the first of each. Special marks an expression whose prices the
// page cannot list; TaskUsage marks prices that depend on plugin task usage,
// listed in TaskTiers when the page can list them. ImagePrices are the keyed
// prices beside a price per image.
type PricingGroupPrice struct {
	PricingPrices
	Tiers        []PricingGroupTier   `json:"tiers,omitempty"`
	TaskTiers    []PricingTaskTier    `json:"task_tiers,omitempty"`
	ImagePrices  []PricingImagePrice  `json:"image_prices,omitempty"`
	RequestRules []PricingRequestRule `json:"request_rules,omitempty"`
	Special      bool                 `json:"special,omitempty"`
	TaskUsage    bool                 `json:"task_usage,omitempty"`
}

// GroupPricing is a pricing row as a viewer below administrator receives it:
// the model's listing and its price in each group it lists, without the
// ratios, price levels or expressions behind those prices. HeadlineGroup is
// the group whose price the model card heads with when no group is chosen;
// TaskBilling files the model under task billing, as its plugin usage schema
// does for administrators.
type GroupPricing struct {
	ModelName              string                       `json:"model_name"`
	Description            string                       `json:"description,omitempty"`
	Icon                   string                       `json:"icon,omitempty"`
	Tags                   string                       `json:"tags,omitempty"`
	VendorID               int                          `json:"vendor_id,omitempty"`
	QuotaType              int                          `json:"quota_type"`
	OwnerBy                string                       `json:"owner_by"`
	EnableGroup            []string                     `json:"enable_groups"`
	SupportedEndpointTypes []constant.EndpointType      `json:"supported_endpoint_types"`
	EndpointExamples       map[string]common.RawMessage `json:"endpoint_examples,omitempty"`
	BillingMode            string                       `json:"billing_mode,omitempty"`
	PricingVersion         string                       `json:"pricing_version,omitempty"`
	HeadlineGroup          string                       `json:"headline_group,omitempty"`
	TaskBilling            bool                         `json:"task_billing,omitempty"`
	GroupPrices            map[string]PricingGroupPrice `json:"group_prices"`
}

// GroupPricingFor gives each row its prices in the groups it lists. groupRatio
// holds the ratio of each group the viewer sees, after the viewer's own group
// ratios; a listed group without one is priced at ratio 1. ownGroups are the
// groups the viewer may use, and viewerGroup the user group the viewer's
// requests are made in, empty when none is listed. Rows are copied; the shared
// pricing is not changed.
func GroupPricingFor(pricing []Pricing, groupRatio map[string]float64, ownGroups []string, viewerGroup string, now time.Time) []GroupPricing {
	rows := make([]GroupPricing, 0, len(pricing))
	imagePrices := keyedImagePrices(ratio_setting.GetModelPriceCopy())
	for _, item := range pricing {
		shape := readPriceShape(item, now, imagePrices[item.ModelName])
		prices := make(map[string]PricingGroupPrice, len(item.EnableGroup))
		for _, group := range item.EnableGroup {
			ratio, ok := groupRatio[group]
			if !ok {
				ratio = 1
			}
			prices[group] = shape.at(ratio)
		}
		rows = append(rows, GroupPricing{
			ModelName:              item.ModelName,
			Description:            item.Description,
			Icon:                   item.Icon,
			Tags:                   item.Tags,
			VendorID:               item.VendorID,
			QuotaType:              item.QuotaType,
			OwnerBy:                item.OwnerBy,
			EnableGroup:            item.EnableGroup,
			SupportedEndpointTypes: item.SupportedEndpointTypes,
			EndpointExamples:       item.EndpointExamples,
			BillingMode:            item.BillingMode,
			PricingVersion:         item.PricingVersion,
			HeadlineGroup:          headlineGroup(item.EnableGroup, viewerGroup, ownGroups, groupRatio),
			TaskBilling:            !item.OrdinaryPricing && len(item.BillingUsageSchema) > 0,
			GroupPrices:            prices,
		})
	}
	return rows
}

// headlineGroup picks the group the model card heads with: the viewer's own
// user group when the model is enabled in it, as the viewer's requests are
// made there unless another group is picked. Otherwise, among the model's
// groups the viewer may use, or all of its groups when it has none of them,
// the first with the lowest configured ratio, or the first group when none
// has a ratio.
func headlineGroup(enableGroups []string, viewerGroup string, ownGroups []string, groupRatio map[string]float64) string {
	if viewerGroup != "" && slices.Contains(enableGroups, viewerGroup) {
		return viewerGroup
	}
	candidates := make([]string, 0, len(enableGroups))
	for _, group := range enableGroups {
		if slices.Contains(ownGroups, group) {
			candidates = append(candidates, group)
		}
	}
	if len(candidates) == 0 {
		candidates = enableGroups
	}
	headline, lowest := "", 0.0
	for _, group := range candidates {
		if ratio, ok := groupRatio[group]; ok && (headline == "" || ratio < lowest) {
			headline, lowest = group, ratio
		}
	}
	if headline == "" && len(candidates) > 0 {
		headline = candidates[0]
	}
	return headline
}

type priceShapeKind int

const (
	priceShapeRatio priceShapeKind = iota
	priceShapePerRequest
	priceShapeExpression
	priceShapeSpecial
	priceShapeTaskUsage
	priceShapeNone
)

// priceShape is what a row's group prices are made of, read once per row.
type priceShape struct {
	kind        priceShapeKind
	row         Pricing
	tiers       []billingexpr.DisplayTier
	headline    []billingexpr.DisplayTier
	taskTiers   []billingexpr.TaskDisplayTier
	taskSchema  map[string]jsplugin.UsageFieldSchema
	rules       []billingexpr.RequestRuleTrace
	imagePrices []PricingImagePrice
	perCall     bool
	perImage    bool
}

// keyedImagePrices files the price rows named <model>#<key> by model, as
// resolveImageKeyPrice in relay/image_handler.go reads them: <key> is parts
// joined by "+", OVER_<N>PX or, for the edits route, EDITS or EDITS#<key>.
func keyedImagePrices(modelPrices map[string]float64) map[string][]PricingImagePrice {
	byModel := make(map[string][]PricingImagePrice)
	for name, price := range modelPrices {
		model, key, found := strings.Cut(name, ratio_setting.ModelPriceKeySeparator)
		if !found || model == "" || key == "" {
			continue
		}
		entry := PricingImagePrice{PerImage: price}
		if rest, isEdits := strings.CutPrefix(key, "EDITS"); isEdits && (rest == "" || strings.HasPrefix(rest, ratio_setting.ModelPriceKeySeparator)) {
			entry.Edits, key = true, strings.TrimPrefix(rest, ratio_setting.ModelPriceKeySeparator)
		}
		if digits, isSurcharge := strings.CutPrefix(key, "OVER_"); isSurcharge && strings.HasSuffix(digits, "PX") {
			if pixels, err := strconv.ParseInt(strings.TrimSuffix(digits, "PX"), 10, 64); err == nil && pixels > 0 {
				entry.OverPixels, key = pixels, ""
			}
		}
		if key != "" {
			parts := strings.Split(key, "+")
			slices.Sort(parts)
			entry.Key = strings.Join(parts, "+")
		}
		byModel[model] = append(byModel[model], entry)
	}
	for _, entries := range byModel {
		slices.SortFunc(entries, func(a, b PricingImagePrice) int {
			if a.Edits != b.Edits {
				if a.Edits {
					return 1
				}
				return -1
			}
			return cmp.Or(cmp.Compare(a.OverPixels, b.OverPixels), cmp.Compare(a.Key, b.Key))
		})
	}
	return byModel
}

func taskDisplayFields(schema map[string]jsplugin.UsageFieldSchema) map[string]billingexpr.TaskDisplayField {
	fields := make(map[string]billingexpr.TaskDisplayField, len(schema))
	for name, field := range schema {
		fields[name] = billingexpr.TaskDisplayField{Type: field.Type, Unit: field.Unit, Enum: field.Enum}
	}
	return fields
}

// readTaskTiers reads the tiers of a price by plugin task usage, and its
// request multipliers when it has tiers; schema labels the tiers.
func (s *priceShape) readTaskTiers(expression string, schema map[string]jsplugin.UsageFieldSchema) {
	s.taskTiers = billingexpr.ReadTaskDisplay(expression, taskDisplayFields(schema))
	if len(s.taskTiers) > 0 {
		s.taskSchema = schema
		s.rules = billingexpr.ReadDisplay(expression).RequestRules
	}
}

// readPriceShape reads a row as the pricing page summarises it: the
// model-level price when ordinary requests still pay it, otherwise the plugin
// prices. imagePrices are the row's keyed image prices.
func readPriceShape(row Pricing, now time.Time, imagePrices []PricingImagePrice) priceShape {
	if row.OrdinaryPricing {
		row.BillingUsageSchema, row.BillingUsageExamples, row.BillingPluginVariants = nil, nil, nil
	}
	shape := priceShape{row: row}
	if len(row.BillingPluginVariants) > 0 {
		taskPriced, ratioPriced := false, false
		for _, variant := range row.BillingPluginVariants {
			if variant.BillingMode == billing_setting.BillingModeRatio {
				ratioPriced = true
			} else if variant.BillingExpr != "" {
				taskPriced = true
			}
		}
		shape.perCall = row.QuotaType == 1 && ratioPriced
		switch {
		case taskPriced:
			shape.kind = priceShapeTaskUsage
			// Prices that differ by plugin are not listed.
			if variant := row.BillingPluginVariants[0]; len(row.BillingPluginVariants) == 1 {
				shape.readTaskTiers(variant.BillingExpr, variant.BillingUsageSchema)
			}
		case shape.perCall:
			shape.kind = priceShapePerRequest
		default:
			shape.kind = priceShapeNone
		}
		return shape
	}
	if row.BillingMode == billing_setting.BillingModeTieredExpr && row.BillingExpr != "" {
		if len(row.BillingUsageSchema) > 0 {
			shape.kind = priceShapeTaskUsage
			shape.readTaskTiers(row.BillingExpr, row.BillingUsageSchema)
			return shape
		}
		display := billingexpr.ReadDisplay(row.BillingExpr)
		shape.rules = display.RequestRules
		if len(display.Tiers) == 0 {
			shape.kind = priceShapeSpecial
			return shape
		}
		shape.kind = priceShapeExpression
		shape.tiers = display.Tiers
		current := display.CurrentTiers(now)
		var tokenTier, requestTier *billingexpr.DisplayTier
		for i := range current {
			if current[i].FixedPrice == nil && tokenTier == nil {
				tokenTier = &current[i]
			}
			if current[i].FixedPrice != nil && requestTier == nil {
				requestTier = &current[i]
			}
		}
		switch {
		case tokenTier != nil && requestTier != nil:
			shape.headline = []billingexpr.DisplayTier{*tokenTier, *requestTier}
		case len(current) > 0:
			shape.headline = current[:1]
		}
		return shape
	}
	if row.QuotaType == 1 {
		shape.kind = priceShapePerRequest
		// The per-call price of an image model, which keyed image prices
		// stand beside, is charged for each image.
		shape.imagePrices = imagePrices
		shape.perImage = len(imagePrices) > 0 || len(row.SupportedEndpointTypes) > 0 &&
			!slices.ContainsFunc(row.SupportedEndpointTypes, func(endpoint constant.EndpointType) bool {
				return endpoint != constant.EndpointTypeImageGeneration
			})
		return shape
	}
	shape.kind = priceShapeRatio
	return shape
}

func priceOf(value float64) *float64 {
	return &value
}

// at gives the shape's prices at a group ratio, multiplied in the order the
// pricing page multiplies them, so the page shows the same digits.
func (s priceShape) at(ratio float64) PricingGroupPrice {
	var price PricingGroupPrice
	row := s.row
	switch s.kind {
	case priceShapeRatio:
		base := row.ModelRatio * 2 * ratio
		price.Input = priceOf(base)
		price.Output = priceOf(base * row.CompletionRatio)
		if row.CacheRatio != nil {
			price.CacheRead = priceOf(base * *row.CacheRatio)
		}
		if row.CreateCacheRatio != nil {
			price.CacheWrite = priceOf(base * *row.CreateCacheRatio)
		}
		if row.ImageRatio != nil {
			price.Image = priceOf(base * *row.ImageRatio)
		}
		if row.AudioRatio != nil {
			price.AudioInput = priceOf(base * *row.AudioRatio)
			if row.AudioCompletionRatio != nil {
				price.AudioOutput = priceOf(base * *row.AudioRatio * *row.AudioCompletionRatio)
			}
		}
	case priceShapePerRequest:
		price.PerRequest = priceOf(row.ModelPrice * ratio)
		price.PerImage = s.perImage
		for _, image := range s.imagePrices {
			image.PerImage *= ratio
			price.ImagePrices = append(price.ImagePrices, image)
		}
	case priceShapeTaskUsage:
		price.TaskUsage = true
		if s.perCall {
			price.PerRequest = priceOf(row.ModelPrice * ratio)
		}
		for _, tier := range s.taskTiers {
			out := PricingTaskTier{Constant: tier.Constant * ratio, UnitPrices: make([]PricingTaskUnitPrice, 0, len(tier.UnitPrices))}
			for _, condition := range tier.Conditions {
				field := s.taskSchema[condition.Field]
				out.Conditions = append(out.Conditions, PricingTaskCondition{
					Field: condition.Field, Value: condition.Value, Boolean: field.Type == "boolean",
					FieldLabel: field.Description, ValueLabel: field.EnumLabels[condition.Value],
				})
			}
			for _, name := range slices.Sorted(maps.Keys(tier.UnitPrices)) {
				field := s.taskSchema[name]
				out.UnitPrices = append(out.UnitPrices, PricingTaskUnitPrice{
					Field: name, Price: tier.UnitPrices[name] * ratio, Unit: field.Unit,
					Label: field.Description, UnitLabel: field.UnitLabel,
				})
			}
			price.TaskTiers = append(price.TaskTiers, out)
		}
	case priceShapeSpecial:
		price.Special = true
	case priceShapeExpression:
		price.Tiers = make([]PricingGroupTier, 0, len(s.tiers))
		for _, tier := range s.tiers {
			price.Tiers = append(price.Tiers, groupTier(tier, ratio))
		}
		for _, tier := range s.headline {
			mergePrices(&price.PricingPrices, groupTier(tier, ratio).PricingPrices)
		}
	}
	if s.kind == priceShapeExpression || s.kind == priceShapeSpecial || len(s.taskTiers) > 0 {
		for _, rule := range s.rules {
			price.RequestRules = append(price.RequestRules, PricingRequestRule{Condition: rule.Cond, Multiplier: rule.Multiplier})
		}
	}
	return price
}

func groupTier(tier billingexpr.DisplayTier, ratio float64) PricingGroupTier {
	out := PricingGroupTier{Condition: tier.ConditionText}
	out.PerImage = tier.ImageCount
	for _, condition := range tier.Conditions {
		out.Conditions = append(out.Conditions, PricingTierCondition{Var: condition.Var, Op: condition.Op, Value: condition.Value})
	}
	if out.Condition == "" && len(tier.Conditions) > 0 {
		out.Condition = tierConditionText(tier.Conditions)
	}
	for _, condition := range tier.TimeConditions {
		out.TimeConditions = append(out.TimeConditions, PricingTimeCondition{Condition: condition.Condition, Matches: condition.Matches})
	}
	if tier.FixedPrice != nil {
		out.PerRequest = priceOf(*tier.FixedPrice * ratio)
		return out
	}
	for variable, coefficient := range tier.Prices {
		value := priceOf(coefficient * ratio)
		switch variable {
		case "p":
			out.Input = value
		case "c":
			out.Output = value
		case "cr":
			out.CacheRead = value
		case "cc":
			out.CacheWrite = value
		case "cc1h":
			out.CacheWrite1h = value
		case "cc12h":
			out.CacheWrite12h = value
		case "img":
			out.Image = value
		case "img_cr":
			out.ImageCacheRead = value
		case "img_o":
			out.ImageOutput = value
		case "ai":
			out.AudioInput = value
		case "ao":
			out.AudioOutput = value
		}
	}
	return out
}

func tierConditionText(conditions []billingexpr.DisplayCondition) string {
	parts := make([]string, 0, len(conditions))
	for _, condition := range conditions {
		parts = append(parts, condition.Var+" "+condition.Op+" "+billingexpr.FormatJSNumber(condition.Value))
	}
	return strings.Join(parts, " && ")
}

// mergePrices adds the prices set in from to into.
func mergePrices(into *PricingPrices, from PricingPrices) {
	for _, pair := range []struct{ to, from **float64 }{
		{&into.Input, &from.Input}, {&into.Output, &from.Output},
		{&into.CacheRead, &from.CacheRead}, {&into.CacheWrite, &from.CacheWrite},
		{&into.CacheWrite1h, &from.CacheWrite1h}, {&into.CacheWrite12h, &from.CacheWrite12h},
		{&into.Image, &from.Image}, {&into.ImageCacheRead, &from.ImageCacheRead},
		{&into.ImageOutput, &from.ImageOutput}, {&into.AudioInput, &from.AudioInput},
		{&into.AudioOutput, &from.AudioOutput}, {&into.PerRequest, &from.PerRequest},
	} {
		if *pair.from != nil && *pair.to == nil {
			*pair.to = *pair.from
		}
	}
	if from.PerRequest != nil {
		into.PerImage = from.PerImage
	}
}
