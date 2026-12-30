package service

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// PhoneBindingData describes an open phone verification: where the code goes,
// how long it is and when another may be asked for.
type PhoneBindingData struct {
	FlowToken   string `json:"flow_token"`
	Phone       string `json:"phone"`
	CodeLength  int    `json:"code_length"`
	ResendAfter int    `json:"resend_after"`
}

// PhoneBindingTarget is the number a signed-in user is to prove: the number
// the account holds, or for an account without one the number asked for. adds
// tells that the number is new to the account, which takes a security proof.
func PhoneBindingTarget(identity AuthIdentity, requested string) (phone string, adds bool, err error) {
	contacts, err := model.GetUserContacts(identity.UserID)
	if err != nil {
		return "", false, err
	}
	if contacts.PhoneVerified() {
		return "", false, model.ErrPhoneNumberProved
	}
	if contacts.Phone != "" {
		return contacts.Phone, false, nil
	}
	phone, err = model.CurrentPhoneNumberFormat().Normalize(requested)
	if err != nil {
		return "", false, err
	}
	return phone, true, model.EnsurePhoneNumberAvailable(phone, identity.UserID)
}

// PhoneBindingOperation is the operation a proof to add phone authorizes.
func PhoneBindingOperation(phone string) (VerificationOperation, error) {
	context, err := common.Marshal(AccountBindingContext{Provider: "phone", Phone: phone})
	return VerificationOperation{Scope: VerificationScopeAccountBind, Context: context}, err
}

// StartPhoneBinding opens a verification of phone and sends its code.
// authorization is the consumed proof to add the number, nil for the number
// the account holds. Started again within the resend wait of the number, it
// sends nothing while the code of the last start can still be entered; any
// other refusal ends it.
func StartPhoneBinding(ctx context.Context, identity AuthIdentity, authorization *model.AuthFlowAuthorization, phone string, client PhoneCodeClient) (*PhoneBindingData, error) {
	token, err := model.CreatePhoneBinding(identity, model.PhoneBindingState{Phone: phone, Authorization: authorization}, loginPhoneStageExpiry())
	if err != nil {
		return nil, err
	}
	data := &PhoneBindingData{
		FlowToken: token, Phone: model.CurrentPhoneNumberFormat().Display(phone), CodeLength: common.PhoneVerificationCodeLength,
	}
	sent, err := sendAccountPhoneCode(ctx, identity, phone, client)
	var wait *model.PhoneCodeWaitError
	switch {
	case errors.As(err, &wait) && model.PhoneCodeLive(ctx, model.AccountPhoneCodeSlot(identity.UserID), phone):
		data.ResendAfter = int(wait.Seconds)
	case err != nil:
		model.AbandonPhoneBinding(identity, token)
		return nil, err
	default:
		data.ResendAfter = sent.ResendAfter
	}
	return data, nil
}

// ResendPhoneBinding sends another code for an open verification.
func ResendPhoneBinding(ctx context.Context, identity AuthIdentity, token string, client PhoneCodeClient) (*PhoneCodeSent, error) {
	state, err := requirePhoneBinding(identity, token)
	if err != nil {
		return nil, err
	}
	return sendAccountPhoneCode(ctx, identity, state.Phone, client)
}

// FinishPhoneBinding checks the code, proves the number on the account and
// uses the code up. A wrong code counts a try. It reports whether the number
// was added to the account.
func FinishPhoneBinding(ctx context.Context, identity AuthIdentity, token, code string) (added bool, err error) {
	state, err := requirePhoneBinding(identity, token)
	if err != nil {
		return false, err
	}
	slot := model.AccountPhoneCodeSlot(identity.UserID)
	if err := model.CheckPhoneCode(ctx, slot, state.Phone, code); err != nil {
		return false, err
	}
	added, err = model.CompletePhoneBinding(identity, token)
	if err != nil {
		return false, err
	}
	model.ConsumePhoneCode(ctx, slot, state.Phone, code)
	return added, nil
}

// sendAccountPhoneCode posts the code for the purpose register: it registers
// the number with the account, and the program that delivers the codes knows
// the two purposes of the contract in phone_code.go.
func sendAccountPhoneCode(ctx context.Context, identity AuthIdentity, phone string, client PhoneCodeClient) (*PhoneCodeSent, error) {
	return SendPhoneCode(ctx, model.PhoneCodePurposeRegister, model.AccountPhoneCodeSlot(identity.UserID), phone, client)
}

// requirePhoneBinding reads an open verification and checks that its number is
// still the one to prove and, for a new number, that its proof still stands.
func requirePhoneBinding(identity AuthIdentity, token string) (*model.PhoneBindingState, error) {
	state, err := model.GetPhoneBinding(identity, token)
	if err != nil {
		return nil, err
	}
	phone, adds, err := PhoneBindingTarget(identity, state.Phone)
	if err != nil {
		return nil, err
	}
	if phone != state.Phone || adds != (state.Authorization != nil) {
		return nil, model.ErrAccountBindingChanged
	}
	if adds {
		operation, err := PhoneBindingOperation(phone)
		if err != nil {
			return nil, err
		}
		if err := ValidateFlowAuthorization(identity, operation, state.Authorization); err != nil {
			return nil, err
		}
	}
	return state, nil
}
