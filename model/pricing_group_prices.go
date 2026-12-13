package model

import (
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/setting/billing_setting"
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

// PricingGroupPrice is a model's price in one group, with the group's ratio
// applied. The embedded prices are the ones the model card heads with: for an
// expression price, those of its first tier, or of its first tier in effect
// now when tiers depend on the time; with tiers priced per token and per
// request, the first of each. Special marks an expression whose prices the
// page cannot list; TaskUsage marks prices that depend on plugin task usage,
// which are not listed.
type PricingGroupPrice struct {
	PricingPrices
	Tiers        []PricingGroupTier   `json:"tiers,omitempty"`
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
	for _, item := range pricing {
		shape := readPriceShape(item, now)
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
	kind     priceShapeKind
	row      Pricing
	tiers    []billingexpr.DisplayTier
	headline []billingexpr.DisplayTier
	rules    []billingexpr.RequestRuleTrace
	perCall  bool
}

// readPriceShape reads a row as the pricing page summarises it: the
// model-level price when ordinary requests still pay it, otherwise the plugin
// prices.
func readPriceShape(row Pricing, now time.Time) priceShape {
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
	case priceShapeTaskUsage:
		price.TaskUsage = true
		if s.perCall {
			price.PerRequest = priceOf(row.ModelPrice * ratio)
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
	if s.kind == priceShapeExpression || s.kind == priceShapeSpecial {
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
