package operation_setting

import (
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Calcium-Ion/go-epay/epay"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

type PaymentSetting struct {
	AmountOptions  []int           `json:"amount_options"`
	AmountDiscount map[int]float64 `json:"amount_discount"` // 充值金额对应的折扣，例如 100 元 0.9 表示 100 元充值享受 9 折优惠

	ComplianceConfirmed    bool   `json:"compliance_confirmed"`
	ComplianceTermsVersion string `json:"compliance_terms_version"`
	ComplianceConfirmedAt  int64  `json:"compliance_confirmed_at"`
	ComplianceConfirmedBy  int    `json:"compliance_confirmed_by"`
	ComplianceConfirmedIP  string `json:"compliance_confirmed_ip"`

	// 易支付签名方式：MD5 使用 EpayKey；RSA 使用商户私钥签名请求、平台公钥验证回调。
	EpaySignType           string `json:"epay_sign_type"`
	EpayMerchantPrivateKey string `json:"epay_merchant_private_key"`
	EpayPlatformPublicKey  string `json:"epay_platform_public_key"`

	// BuyerNameRequired makes a buyer's first and last name a condition of an
	// Epay order and sends them to the payment provider with the order.
	BuyerNameRequired bool `json:"buyer_name_required"`

	// EpaySameWindow sends the buyer to the Epay provider's payment page in the
	// window the order was made in. Off, the page opens in a new tab as before.
	EpaySameWindow bool `json:"epay_same_window"`

	// VerifiedEmailRequired and VerifiedPhoneRequired make a verified email
	// address and a verified phone number, each on its own, a condition of
	// starting a payment for a top-up or a plan.
	VerifiedEmailRequired bool `json:"verified_email_required"`
	VerifiedPhoneRequired bool `json:"verified_phone_required"`

	// SubscriptionGroupOrder lists groups from the lowest to the highest. A
	// subscription never moves a user from one of them to a lower one. Empty,
	// and for a group it does not name, subscriptions move groups as they did.
	SubscriptionGroupOrder []string `json:"subscription_group_order"`

	// SubscriptionPlanTabs lays the purchase page's plans out in tabs, in this
	// order. Empty, the page lists the plans in one grid as it did.
	SubscriptionPlanTabs SubscriptionPlanTabs `json:"subscription_plan_tabs"`

	// OrderPaymentLookupURL is where the Epay provider answers what it has on
	// record about the payments of orders. Empty, the order history shows what
	// this site knows by itself.
	OrderPaymentLookupURL string `json:"order_payment_lookup_url"`

	// OrderHistoryDays is how many days back users see their own orders. 0
	// shows them all.
	OrderHistoryDays int `json:"order_history_days"`
}

// SubscriptionPlanTab is one tab of the purchase page's plans: the plans that
// move their buyer to Group, or with an empty Group the plans that change no
// group. Label names the tab and Tagline is one line under the name, each by
// interface language code.
type SubscriptionPlanTab struct {
	Group   string            `json:"group"`
	Label   map[string]string `json:"label,omitempty"`
	Tagline map[string]string `json:"tagline,omitempty"`
}

// SubscriptionPlanTabs is the ordered list of the purchase page's plan tabs.
type SubscriptionPlanTabs []SubscriptionPlanTab

const CurrentComplianceTermsVersion = "v1"

const (
	EpaySignTypeMD5 = "MD5"
	EpaySignTypeRSA = "RSA"

	EpaySignTypeOptionKey           = "payment_setting.epay_sign_type"
	EpayMerchantPrivateKeyOptionKey = "payment_setting.epay_merchant_private_key"
	EpayPlatformPublicKeyOptionKey  = "payment_setting.epay_platform_public_key"
)

// SubscriptionGroupOrderOptionKey is the option that stores the subscription
// group order.
const SubscriptionGroupOrderOptionKey = "payment_setting.subscription_group_order"

// SubscriptionPlanTabsOptionKey is the option that stores the purchase page's
// plan tabs.
const SubscriptionPlanTabsOptionKey = "payment_setting.subscription_plan_tabs"

// OrderPaymentLookupURLOptionKey is the option that stores the address of the
// Epay provider's payment records.
const OrderPaymentLookupURLOptionKey = "payment_setting.order_payment_lookup_url"

// OrderHistoryDaysOptionKey is the option that stores how many days back users
// see their own orders.
const OrderHistoryDaysOptionKey = "payment_setting.order_history_days"

const maxOrderHistoryDays = 100000

// maxSubscriptionPlanTabTextLength bounds one label or tagline text of a plan
// tab, in characters. /api/status answers the tabs to every visitor.
const maxSubscriptionPlanTabTextLength = 100

// 默认配置
var paymentSetting = PaymentSetting{
	AmountOptions:  []int{10, 20, 50, 100, 200, 500},
	AmountDiscount: map[int]float64{},
	// 没有保存过签名方式的站点按 MD5 运行，升级后行为不变。
	EpaySignType: EpaySignTypeMD5,
	// No group is ranked until an order is saved.
	SubscriptionGroupOrder: []string{},
	// The plans are in one grid until tabs are saved.
	SubscriptionPlanTabs: SubscriptionPlanTabs{},
	OrderHistoryDays:     30,
}

func init() {
	// 注册到全局配置管理器
	config.GlobalConfig.Register("payment_setting", &paymentSetting)
}

func GetPaymentSetting() *PaymentSetting {
	return &paymentSetting
}

func IsPaymentComplianceConfirmed() bool {
	return paymentSetting.ComplianceConfirmed &&
		paymentSetting.ComplianceTermsVersion == CurrentComplianceTermsVersion
}

// GetSubscriptionGroupOrder returns the subscription group order, the lowest
// group first.
func GetSubscriptionGroupOrder() []string {
	// The order is written under OptionMapRWMutex by the option update path.
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return slices.Clone(paymentSetting.SubscriptionGroupOrder)
}

// SubscriptionGroupBelow reports whether the subscription group order ranks
// group below other. It is false unless the order names both.
func SubscriptionGroupBelow(group, other string) bool {
	order := GetSubscriptionGroupOrder()
	rank := slices.Index(order, group)
	return rank >= 0 && rank < slices.Index(order, other)
}

// ValidateSubscriptionGroupOrderJSON refuses a subscription group order that
// is not a JSON array of distinct group names.
func ValidateSubscriptionGroupOrderJSON(value string) error {
	var order []string
	valid := common.GetJsonType(common.RawMessage(value)) == "array" && common.UnmarshalJsonStr(value, &order) == nil
	for i, group := range order {
		valid = valid && group != "" && group == strings.TrimSpace(group) && !slices.Contains(order[:i], group)
	}
	if !valid {
		return common.NewMessage("Subscription group order must be a JSON array of distinct group names")
	}
	return nil
}

// UnmarshalJSON reads the plan tabs from a JSON array of objects, each with a
// group name and optionally a label and a tagline that are objects of texts
// by language code. It refuses any other form, a group named twice and a text
// over the length limit, and then leaves no tab.
func (tabs *SubscriptionPlanTabs) UnmarshalJSON(data []byte) error {
	*tabs = SubscriptionPlanTabs{}
	notAList := common.NewMessage("Subscription plan tabs must be a JSON array of objects, each with a group name and optionally a label and a tagline")
	var items []map[string]common.RawMessage
	if common.GetJsonType(data) != "array" || common.Unmarshal(data, &items) != nil {
		return notAList
	}
	parsed := make(SubscriptionPlanTabs, 0, len(items))
	for _, item := range items {
		var tab SubscriptionPlanTab
		if common.GetJsonType(item["group"]) != "string" || common.Unmarshal(item["group"], &tab.Group) != nil {
			return notAList
		}
		// A plan's group is compared without the spaces around it.
		tab.Group = strings.TrimSpace(tab.Group)
		if slices.ContainsFunc(parsed, func(other SubscriptionPlanTab) bool { return other.Group == tab.Group }) {
			return common.NewMessage(`Subscription plan tabs name the group "{{group}}" more than once`, map[string]any{"group": tab.Group})
		}
		for member, value := range item {
			texts := &tab.Label
			switch member {
			case "group":
				continue
			case "label":
			case "tagline":
				texts = &tab.Tagline
			default:
				return notAList
			}
			if common.GetJsonType(value) != "object" || common.Unmarshal(value, texts) != nil {
				return common.NewMessage("The label and the tagline of a subscription plan tab must each be a JSON object of texts by language code")
			}
			for _, text := range *texts {
				if utf8.RuneCountInString(text) > maxSubscriptionPlanTabTextLength {
					return common.NewMessage("Each label and tagline of a subscription plan tab is limited to {{max}} characters", map[string]any{"max": maxSubscriptionPlanTabTextLength})
				}
			}
		}
		parsed = append(parsed, tab)
	}
	*tabs = parsed
	return nil
}

// ValidateSubscriptionPlanTabsJSON refuses plan tabs that the purchase page
// could not draw, with the reason.
func ValidateSubscriptionPlanTabsJSON(value string) error {
	return new(SubscriptionPlanTabs).UnmarshalJSON([]byte(value))
}

// GetOrderPaymentLookupURL returns the address of the Epay provider's payment
// records, empty when there is none.
func GetOrderPaymentLookupURL() string {
	// The address is written under OptionMapRWMutex by the option update path.
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return paymentSetting.OrderPaymentLookupURL
}

// ValidateOrderPaymentLookupURL refuses an address that is not a full http or
// https one. An empty value turns the lookup off.
func ValidateOrderPaymentLookupURL(value string) error {
	if value == "" {
		return nil
	}
	address, err := url.Parse(value)
	if err != nil || (address.Scheme != "http" && address.Scheme != "https") || address.Host == "" {
		return common.NewMessage("The order payment lookup address must be empty or a full http or https address")
	}
	return nil
}

// ValidateOrderHistoryDays refuses a number of days the order history cannot
// count back.
func ValidateOrderHistoryDays(value string) error {
	days, err := strconv.Atoi(value)
	if err != nil || days < 0 || days > maxOrderHistoryDays {
		return common.NewMessage("The days of order history must be a whole number from 0 to {{max}}, 0 for no limit", map[string]any{"max": maxOrderHistoryDays})
	}
	return nil
}

// ValidateEpaySignOption checks a change to the Epay signing settings against
// the saved ones. While RSA is active, both keys must parse; under MD5 only a
// newly entered key is checked.
func ValidateEpaySignOption(key, value string) error {
	if key != EpaySignTypeOptionKey && key != EpayMerchantPrivateKeyOptionKey && key != EpayPlatformPublicKeyOptionKey {
		return nil
	}
	// Saved values are written under OptionMapRWMutex by the option update path.
	common.OptionMapRWMutex.RLock()
	signType := paymentSetting.EpaySignType
	privateKey := paymentSetting.EpayMerchantPrivateKey
	publicKey := paymentSetting.EpayPlatformPublicKey
	common.OptionMapRWMutex.RUnlock()
	switch key {
	case EpaySignTypeOptionKey:
		if value != EpaySignTypeMD5 && value != EpaySignTypeRSA {
			return common.NewMessage("Epay signature type must be MD5 or RSA")
		}
		signType = value
	case EpayMerchantPrivateKeyOptionKey:
		privateKey = value
	case EpayPlatformPublicKeyOptionKey:
		publicKey = value
	}
	rsaActive := signType == EpaySignTypeRSA
	if rsaActive || (key == EpayMerchantPrivateKeyOptionKey && strings.TrimSpace(value) != "") {
		if _, err := epay.ParseRSAPrivateKey(privateKey); err != nil {
			return common.NewMessage("The Epay merchant private key is missing or invalid")
		}
	}
	if rsaActive || (key == EpayPlatformPublicKeyOptionKey && strings.TrimSpace(value) != "") {
		if _, err := epay.ParseRSAPublicKey(publicKey); err != nil {
			return common.NewMessage("The Epay platform public key is missing or invalid")
		}
	}
	return nil
}
