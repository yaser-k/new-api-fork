package operation_setting

import (
	"slices"
	"strings"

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

	// SubscriptionGroupOrder lists groups from the lowest to the highest. A
	// subscription never moves a user from one of them to a lower one. Empty,
	// and for a group it does not name, subscriptions move groups as they did.
	SubscriptionGroupOrder []string `json:"subscription_group_order"`
}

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

// 默认配置
var paymentSetting = PaymentSetting{
	AmountOptions:  []int{10, 20, 50, 100, 200, 500},
	AmountDiscount: map[int]float64{},
	// 没有保存过签名方式的站点按 MD5 运行，升级后行为不变。
	EpaySignType: EpaySignTypeMD5,
	// No group is ranked until an order is saved.
	SubscriptionGroupOrder: []string{},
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
