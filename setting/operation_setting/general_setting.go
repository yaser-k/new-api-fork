package operation_setting

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

// 额度展示类型
const (
	QuotaDisplayTypeUSD    = "USD"
	QuotaDisplayTypeCNY    = "CNY"
	QuotaDisplayTypeTokens = "TOKENS"
	QuotaDisplayTypeCustom = "CUSTOM"
)

type GeneralSetting struct {
	DocsLink            string `json:"docs_link"`
	PingIntervalEnabled bool   `json:"ping_interval_enabled"`
	PingIntervalSeconds int    `json:"ping_interval_seconds"`
	// 当前站点额度展示类型：USD / CNY / TOKENS
	QuotaDisplayType string `json:"quota_display_type"`
	// 自定义货币符号，用于 CUSTOM 展示类型
	CustomCurrencySymbol string `json:"custom_currency_symbol"`
	// 自定义货币与美元汇率（1 USD = X Custom）
	CustomCurrencyExchangeRate float64 `json:"custom_currency_exchange_rate"`
	// Show every group that has a group ratio on the pricing page, with its
	// models, to every viewer. Display only: which groups a user may use is
	// unchanged.
	PricingShowAllGroups bool `json:"pricing_show_all_groups"`
	// Groups that showing every group never adds to the pricing page. A viewer
	// who may use one of them still sees it.
	PricingHiddenGroups []string `json:"pricing_hidden_groups"`
	// Display names of groups on the pricing page, by group and then by
	// interface language code, such as {"standard": {"en": "Standard"}}.
	// Display only: a group keeps its name everywhere else.
	PricingGroupLabels map[string]map[string]string `json:"pricing_group_labels"`
}

// PricingGroupLabelsOptionKey is the option that stores the pricing page's
// group display names.
const PricingGroupLabelsOptionKey = "general_setting.pricing_group_labels"

// 默认配置
var generalSetting = GeneralSetting{
	DocsLink:                   "https://docs.newapi.pro",
	PingIntervalEnabled:        false,
	PingIntervalSeconds:        60,
	QuotaDisplayType:           QuotaDisplayTypeUSD,
	CustomCurrencySymbol:       "¤",
	CustomCurrencyExchangeRate: 1.0,
	PricingShowAllGroups:       false,
	PricingHiddenGroups:        []string{},
	PricingGroupLabels:         map[string]map[string]string{},
}

func init() {
	// 注册到全局配置管理器
	config.GlobalConfig.Register("general_setting", &generalSetting)
}

func GetGeneralSetting() *GeneralSetting {
	return &generalSetting
}

// IsPricingShowAllGroups reports whether the pricing page lists every group
// with a group ratio, not only the groups the viewer may use.
func IsPricingShowAllGroups() bool {
	return generalSetting.PricingShowAllGroups
}

// GetPricingHiddenGroups returns the groups that listing every group on the
// pricing page leaves out.
func GetPricingHiddenGroups() []string {
	return generalSetting.PricingHiddenGroups
}

// GetPricingGroupLabels returns the pricing page's group display names, by
// group and then by interface language code.
func GetPricingGroupLabels() map[string]map[string]string {
	return generalSetting.PricingGroupLabels
}

// ValidatePricingGroupLabelsJSON refuses group display names that are not a
// JSON object of groups, each an object of labels by language code.
func ValidatePricingGroupLabelsJSON(value string) error {
	var labels map[string]map[string]string
	valid := common.GetJsonType(common.RawMessage(value)) == "object" && common.UnmarshalJsonStr(value, &labels) == nil
	for _, groupLabels := range labels {
		valid = valid && groupLabels != nil
	}
	if !valid {
		return common.NewMessage("Pricing group labels must be a JSON object of groups, each an object of labels by language code")
	}
	return nil
}

// IsCurrencyDisplay 是否以货币形式展示（美元或人民币）
func IsCurrencyDisplay() bool {
	return generalSetting.QuotaDisplayType != QuotaDisplayTypeTokens
}

// IsCNYDisplay 是否以人民币展示
func IsCNYDisplay() bool {
	return generalSetting.QuotaDisplayType == QuotaDisplayTypeCNY
}

// GetQuotaDisplayType 返回额度展示类型
func GetQuotaDisplayType() string {
	return generalSetting.QuotaDisplayType
}

// GetCurrencySymbol 返回当前展示类型对应符号
func GetCurrencySymbol() string {
	switch generalSetting.QuotaDisplayType {
	case QuotaDisplayTypeUSD:
		return "$"
	case QuotaDisplayTypeCNY:
		return "¥"
	case QuotaDisplayTypeCustom:
		if generalSetting.CustomCurrencySymbol != "" {
			return generalSetting.CustomCurrencySymbol
		}
		return "¤"
	default:
		return ""
	}
}

// GetUsdToCurrencyRate 返回 1 USD = X <currency> 的 X（TOKENS 不适用）
func GetUsdToCurrencyRate(usdToCny float64) float64 {
	switch generalSetting.QuotaDisplayType {
	case QuotaDisplayTypeUSD:
		return 1
	case QuotaDisplayTypeCNY:
		return usdToCny
	case QuotaDisplayTypeCustom:
		if generalSetting.CustomCurrencyExchangeRate > 0 {
			return generalSetting.CustomCurrencyExchangeRate
		}
		return 1
	default:
		return 1
	}
}
