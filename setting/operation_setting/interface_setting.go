package operation_setting

import (
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

const (
	// InterfaceTextOverridesOption is the option key of TextOverrides.
	InterfaceTextOverridesOption = "interface_setting.text_overrides"
	// InterfacePaymentTaxPercentOption is the option key of PaymentTaxPercent.
	InterfacePaymentTaxPercentOption = "interface_setting.payment_tax_percent"
	// InterfacePurchaseHelpLinkOption is the option key of PurchaseHelpLink.
	InterfacePurchaseHelpLinkOption = "interface_setting.purchase_help_link"
	// InterfacePurchaseNoticeLinkOption is the option key of PurchaseNoticeLink.
	InterfacePurchaseNoticeLinkOption = "interface_setting.purchase_notice_link"
	// InterfacePricingCurrencyViewsOption is the option key of PricingCurrencyViews.
	InterfacePricingCurrencyViewsOption = "interface_setting.pricing_currency_views"
	// maxPurchaseLinkLength bounds a purchase page link, in bytes.
	maxPurchaseLinkLength = 2000
	// maxTextOverridesPerLanguage bounds the texts one language may replace.
	maxTextOverridesPerLanguage = 500
	// maxTextOverrideLength bounds one replacement text, in characters.
	maxTextOverrideLength = 500
)

// InterfaceSetting holds an operator's choices for the web interface's
// languages and texts. Every field is optional: left empty, the interface
// behaves as it does without this setting (every shipped language, the
// browser's language first, the general custom currency symbol, the shipped
// texts, payment amounts without a currency name, plan prices in US dollars).
type InterfaceSetting struct {
	// Languages lists the interface language codes the language menu offers,
	// in the order it offers them (for example ["en", "fr"]). Empty offers
	// every language the interface ships.
	Languages []string `json:"languages"`
	// DefaultLanguage is the language a visitor sees until they choose one.
	// Empty keeps the language the browser asks for.
	DefaultLanguage string `json:"default_language"`
	// CurrencySymbols maps an interface language code to the symbol shown for
	// a custom currency in that language. A language without an entry uses
	// general_setting.custom_currency_symbol, which the backend also uses.
	CurrencySymbols map[string]string `json:"currency_symbols"`
	// KeepHeaderLTR keeps the top bars laid out left to right in a
	// right-to-left interface language: the logo stays at the left and the
	// actions at the right, while the navigation links and the page keep the
	// language's direction. False mirrors the bars with the page.
	KeepHeaderLTR bool `json:"keep_header_ltr"`
	// TextOverrides maps an interface language code to the interface texts an
	// operator replaces in that language: source text (the key of the
	// interface's locale files) to the text shown instead. A text without an
	// entry keeps its shipped translation.
	TextOverrides map[string]map[string]string `json:"text_overrides"`
	// PaymentCurrencyNames maps an interface language code to the name of the
	// currency customers pay in, shown beside every amount to pay. A language
	// without an entry shows the amounts alone.
	PaymentCurrencyNames map[string]string `json:"payment_currency_names"`
	// PlanPriceByTopupPrice shows a subscription plan's price as the plan price
	// multiplied by the top-up price (the Price option, payment currency per
	// US dollar), rounded to a whole number and followed by the payment
	// currency name. False shows the plan price in US dollars.
	PlanPriceByTopupPrice bool `json:"plan_price_by_topup_price"`
	// PaymentTaxPercent is for display only. Above zero, every amount to pay
	// is shown with the tax on it (the amount times the percent, rounded to a
	// whole number) and their total. The app itself charges no tax: the
	// payment gateway behind it adds the tax to what the customer pays.
	PaymentTaxPercent float64 `json:"payment_tax_percent"`
	// PurchaseHelpLink is the address of a page that explains what is sold
	// and how use is counted. Set, the purchase page shows a link to it beside
	// the title of the top-up form and of the plans. Empty shows no link.
	PurchaseHelpLink string `json:"purchase_help_link"`
	// PurchaseNoticeLink is the address the purchase page's notice line leads
	// to. The notice's text is the interface text "Purchase_notice", which
	// ships empty: the line shows only where TextOverrides gives it a text,
	// and is a link only when this address is set.
	PurchaseNoticeLink string `json:"purchase_notice_link"`
	// PricingCurrencyViews lists the views the pricing pages offer their
	// prices in, in the order their switch shows them: CUSTOM (the custom
	// currency), USD and site (the site's quota display). The first is what a
	// visitor sees until they choose. Empty keeps the views the site's quota
	// display offers by itself.
	PricingCurrencyViews []string `json:"pricing_currency_views"`
	// QuotaUsdView lets a viewer read usage and remaining quota in US dollars
	// on a site that displays quota. It never applies to what is purchased.
	QuotaUsdView bool `json:"quota_usd_view"`
}

var interfaceSetting = InterfaceSetting{
	Languages:       []string{},
	DefaultLanguage: "",
	CurrencySymbols: map[string]string{},
	KeepHeaderLTR:   false,

	TextOverrides:         map[string]map[string]string{},
	PaymentCurrencyNames:  map[string]string{},
	PlanPriceByTopupPrice: false,
	PaymentTaxPercent:     0,
	PurchaseHelpLink:      "",
	PurchaseNoticeLink:    "",
	PricingCurrencyViews:  []string{},
	QuotaUsdView:          false,
}

func init() {
	config.GlobalConfig.Register("interface_setting", &interfaceSetting)
}

// GetInterfaceSetting returns the interface language setting.
func GetInterfaceSetting() *InterfaceSetting {
	return &interfaceSetting
}

// ValidateInterfaceTextOverrides checks a text_overrides option value before
// it is saved: a JSON object of language code to (source text to replacement),
// within the per-language and per-text limits. The whole setting is answered
// by /api/status, so the limits keep that answer small.
func ValidateInterfaceTextOverrides(value string) error {
	var overrides map[string]map[string]string
	if err := common.UnmarshalJsonStr(value, &overrides); err != nil {
		return fmt.Errorf("interface text overrides must be a JSON object of language code to an object of source text to replacement text: %w", err)
	}
	for language, texts := range overrides {
		if len(texts) > maxTextOverridesPerLanguage {
			return fmt.Errorf("interface text overrides for language %q have %d entries; the limit is %d", language, len(texts), maxTextOverridesPerLanguage)
		}
		for source, text := range texts {
			if utf8.RuneCountInString(text) > maxTextOverrideLength {
				return fmt.Errorf("the interface text override of %q in language %q is longer than %d characters", source, language, maxTextOverrideLength)
			}
		}
	}
	return nil
}

// ValidateInterfacePaymentTaxPercent checks a payment_tax_percent option value
// before it is saved: a number from 0 to 100. The value is answered by
// /api/status, which cannot carry a number that is not finite.
func ValidateInterfacePaymentTaxPercent(value string) error {
	percent, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil || math.IsNaN(percent) || percent < 0 || percent > 100 {
		return fmt.Errorf("the payment tax percent must be a number from 0 to 100")
	}
	return nil
}

// ValidateInterfacePurchaseHelpLink checks a purchase_help_link option value
// before it is saved (see validatePurchaseLink).
func ValidateInterfacePurchaseHelpLink(value string) error {
	return validatePurchaseLink("purchase help link", value)
}

// ValidateInterfacePurchaseNoticeLink checks a purchase_notice_link option
// value before it is saved (see validatePurchaseLink).
func ValidateInterfacePurchaseNoticeLink(value string) error {
	return validatePurchaseLink("purchase notice link", value)
}

// ValidateInterfacePricingCurrencyViews checks a pricing_currency_views option
// value before it is saved: a JSON array of the known views, each at most once.
func ValidateInterfacePricingCurrencyViews(value string) error {
	var views []string
	valid := common.GetJsonType(common.RawMessage(value)) == "array" && common.UnmarshalJsonStr(value, &views) == nil
	known := []string{QuotaDisplayTypeCustom, QuotaDisplayTypeUSD, "site"}
	for i, view := range views {
		valid = valid && slices.Contains(known, view) && !slices.Contains(views[:i], view)
	}
	if !valid {
		return common.NewMessage("Pricing currency views must be a JSON array of CUSTOM, USD and site, each at most once")
	}
	return nil
}

// validatePurchaseLink accepts an empty value, an http or https address, or a
// path on this site (one leading slash). The interface puts the value in a
// link's href, so a value of any other form is refused.
func validatePurchaseLink(name string, value string) error {
	invalid := fmt.Errorf("the %s must be empty, an http or https address, or a path on this site that starts with one slash", name)
	if value == "" {
		return nil
	}
	if len(value) > maxPurchaseLinkLength || strings.ContainsAny(value, " \t\r\n\\") {
		return invalid
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return invalid
	}
	if parsed.Scheme == "" && parsed.Host == "" {
		if strings.HasPrefix(value, "/") && !strings.HasPrefix(value, "//") {
			return nil
		}
		return invalid
	}
	if (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return invalid
	}
	return nil
}
