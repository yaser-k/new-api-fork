package model

import (
	"errors"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
)

// ErrPhoneNumberProved refuses a verification of a number that is proved.
var ErrPhoneNumberProved = common.NewMessage("The phone number of this account is already verified")

// UserContacts is where an account can be reached and what of it is proved.
type UserContacts struct {
	Email           string
	Phone           string
	PhoneVerifiedAt int64
}

// EmailVerified reports whether the account holds a verified email address.
// An address is stored only once a code or an invitation sent to it came
// back, or with the sign-up through an OAuth provider that names it, so an
// address the account holds counts as verified.
func (contacts UserContacts) EmailVerified() bool {
	return contacts.Email != ""
}

// PhoneVerified reports whether the account holds a proved phone number.
func (contacts UserContacts) PhoneVerified() bool {
	return contacts.Phone != "" && contacts.PhoneVerifiedAt != 0
}

// GetUserContacts reads an account's contacts from the database.
func GetUserContacts(userID int) (*UserContacts, error) {
	var contacts UserContacts
	err := DB.Model(&User{}).Select("COALESCE(email, '') AS email, COALESCE(phone, '') AS phone, phone_verified_at").
		Where("id = ?", userID).Take(&contacts).Error
	if err != nil {
		return nil, err
	}
	return &contacts, nil
}

// AccountPhoneCodeSlot is the slot of the code a signed-in user proves a
// number with. It is the user's, not one flow's: a verification started again
// within the resend wait still takes the code that is on its way.
func AccountPhoneCodeSlot(userID int) string {
	return "account:" + strconv.Itoa(userID)
}

// PhoneBindingState is the server-owned payload of a signed-in user's phone
// verification: the number the code goes to and, when the account does not
// hold that number yet, the consumed authorization to add it.
type PhoneBindingState struct {
	Phone         string                 `json:"phone"`
	Authorization *AuthFlowAuthorization `json:"authorization,omitempty"`
}

func phoneBindingMatch(identity AuthSessionIdentity) AuthFlowMatch {
	return AuthFlowMatch{Purpose: AuthFlowPurposePhoneBinding, UserId: identity.UserID, SessionId: identity.SessionID}
}

func CreatePhoneBinding(identity AuthSessionIdentity, state PhoneBindingState, expiresAt time.Time) (string, error) {
	payload, err := common.Marshal(state)
	if err != nil {
		return "", err
	}
	token, _, err := CreateAuthFlow(AuthFlowCreate{
		Purpose: AuthFlowPurposePhoneBinding, UserId: identity.UserID, SessionId: identity.SessionID,
		Payload: string(payload), ExpiresAt: expiresAt,
	})
	return token, err
}

func GetPhoneBinding(identity AuthSessionIdentity, token string) (*PhoneBindingState, error) {
	flow, err := GetAuthFlow(token, phoneBindingMatch(identity))
	if err != nil {
		return nil, err
	}
	return readPhoneBinding(flow)
}

func readPhoneBinding(flow *AuthFlow) (*PhoneBindingState, error) {
	var state PhoneBindingState
	if err := common.UnmarshalJsonStr(flow.Payload, &state); err != nil || state.Phone == "" {
		return nil, ErrAuthFlowInvalid
	}
	return &state, nil
}

// AbandonPhoneBinding ends a verification whose code could not be sent.
func AbandonPhoneBinding(identity AuthSessionIdentity, token string) {
	_, _ = ConsumeAuthFlow(token, phoneBindingMatch(identity))
}

// CompletePhoneBinding ends the verification and, in the same transaction,
// proves the number the account holds, or adds the number to an account that
// holds none. A number is never replaced here: that is the administrator's
// edit. It reports whether the number was added.
func CompletePhoneBinding(identity AuthSessionIdentity, token string) (added bool, err error) {
	_, err = ConsumeAuthFlowWithAction(token, phoneBindingMatch(identity), func(tx *gorm.DB, flow *AuthFlow) error {
		state, err := readPhoneBinding(flow)
		if err != nil {
			return err
		}
		if err := ValidateAuthSessionWithTx(tx, identity); err != nil {
			return err
		}
		account, err := getUserVerificationState(tx, identity.UserID, true)
		if err != nil {
			return err
		}
		switch {
		case account.Phone == state.Phone && account.PhoneVerifiedAt == 0:
			err := MarkPhoneNumberProvedWithTx(tx, identity.UserID, state.Phone)
			if errors.Is(err, ErrAuthFlowInvalid) {
				return ErrAccountBindingChanged
			}
			return err
		case account.Phone == "" && state.Authorization != nil:
			if err := ensurePhoneNumberAvailableWithTx(tx, state.Phone, identity.UserID); err != nil {
				return err
			}
			added = true
			return phoneNumberConflict(tx.Model(&User{}).Where("id = ?", identity.UserID).Updates(map[string]any{
				"phone": state.Phone, "phone_verified_at": time.Now().Unix(),
			}).Error)
		}
		return ErrAccountBindingChanged
	})
	return added && err == nil, err
}
