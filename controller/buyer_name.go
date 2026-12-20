package controller

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Calcium-Ion/go-epay/epay"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

const buyerNamePartMaxLength = 50

// buyerNamePart returns one part of a buyer's name without the space around
// it. It is refused unless it is text of 1 to 50 characters with a letter in
// it and no control or invisible formatting character; the joiners that some
// scripts write names with are kept.
func buyerNamePart(value any) (string, bool) {
	text, ok := value.(string)
	if !ok {
		return "", false
	}
	text = strings.TrimSpace(text)
	if text == "" || utf8.RuneCountInString(text) > buyerNamePartMaxLength {
		return "", false
	}
	hasLetter := false
	for _, r := range text {
		switch {
		case unicode.IsLetter(r):
			hasLetter = true
		case r == '\u200c' || r == '\u200d':
		case unicode.Is(unicode.C, r):
			return "", false
		}
	}
	return text, hasLetter
}

// epayBuyerParam returns the value of Epay's optional field `param` for an
// order of this user: empty while the buyer's name is not required, otherwise
// the name as JSON. A required name that is missing is an error for the buyer.
func epayBuyerParam(userId int) (string, error) {
	if !operation_setting.GetPaymentSetting().BuyerNameRequired {
		return "", nil
	}
	setting, err := model.GetUserSetting(userId, true)
	if err != nil {
		return "", err
	}
	firstName, firstOk := buyerNamePart(setting.FirstName)
	lastName, lastOk := buyerNamePart(setting.LastName)
	if !firstOk || !lastOk {
		return "", common.NewMessage("Enter your first and last name before paying")
	}
	param, err := common.Marshal(map[string]string{"buyer": firstName + " " + lastName})
	if err != nil {
		return "", err
	}
	return string(param), nil
}

// epayPurchase prepares an Epay order request; a buyer param, when there is
// one, is added to it and the request is signed again so that the signature
// covers it.
func epayPurchase(client *epay.Client, args *epay.PurchaseArgs, buyerParam string) (string, map[string]string, error) {
	uri, params, err := client.Purchase(args)
	if err != nil || buyerParam == "" {
		return uri, params, err
	}
	params["param"] = buyerParam
	params, err = client.SignParams(params)
	if err != nil {
		return "", nil, err
	}
	return uri, params, nil
}
