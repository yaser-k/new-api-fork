package service

import (
	"context"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const LoginVerificationTTL = 5 * time.Minute

// VerificationMethodPhone is the code sent to the account's phone number. It
// is not one of the alternatives securityVerificationPolicy offers but a stage
// of its own: with the phone verification switch on, a sign-in to an account
// whose number is not proved asks for it after the second factor (two-factor
// or Passkey) when the account has one, and before the session is made. The
// second factor's flow is consumed and the phone stage opens in its place
// (model.AdvanceLoginFlow); the phone stage's payload names the number and
// the second factor that was completed.
const VerificationMethodPhone = "phone"

type LoginChallenge struct {
	RequireVerification bool                       `json:"require_verification"`
	FlowToken           string                     `json:"flow_token"`
	ExpiresAt           int64                      `json:"expires_at"`
	Methods             []VerificationMethodOption `json:"methods"`
	// PhonePending tells, on a second-factor challenge, that a code to the
	// account's phone number follows.
	PhonePending bool                 `json:"phone_pending,omitempty"`
	Phone        *LoginPhoneChallenge `json:"phone,omitempty"`
}

// LoginPhoneChallenge describes the phone stage: the last digits of the
// number, the code length and the seconds before another code can be sent.
type LoginPhoneChallenge struct {
	LastDigits  string `json:"last_digits"`
	CodeLength  int    `json:"code_length"`
	ResendAfter int    `json:"resend_after"`
}

const loginPhoneLastDigits = 2

// LegacyGitHubMigration is a GitHub binding rewrite from the stored login name
// to the numeric account ID. On the login path it waits for the login
// verification and is written in the transaction that issues the session.
type LegacyGitHubMigration struct {
	GitHubID string
	LegacyID string
}

// loginFlowPayload stays comparable; completion compares it with the bound copy.
type loginFlowPayload struct {
	AuthVersion int64  `json:"auth_version"`
	LoginMethod string `json:"login_method"`
	// The GitHub binding rewrite waiting for this verification, if any.
	PendingGitHubID       string `json:"pending_github_id,omitempty"`
	PendingGitHubLegacyID string `json:"pending_github_legacy_id,omitempty"`
	// A phone stage names the number its code goes to and the second factor
	// completed before it, if any; both are empty in a second-factor stage.
	Phone        string `json:"phone,omitempty"`
	FactorMethod string `json:"factor_method,omitempty"`
}

// LoginVerification is server-owned state read from a primary-authenticated flow.
// It is never constructed from a user ID or an authentication claim in a request.
type LoginVerification struct {
	Flow    *model.AuthFlow
	State   *model.UserVerificationState
	payload loginFlowPayload
}

func StartLoginVerification(user *model.User, loginMethod string, migration *LegacyGitHubMigration) (*LoginChallenge, error) {
	if user == nil || user.Id <= 0 || user.AuthVersion <= 0 || loginMethod == "" {
		return nil, model.ErrAuthFlowInvalid
	}
	state, err := model.GetUserVerificationState(user.Id)
	if err != nil {
		return nil, err
	}
	if state.Status != common.UserStatusEnabled || state.AuthVersion != user.AuthVersion {
		return nil, model.ErrUserSessionInactive
	}
	methods, err := securityVerificationPolicy(VerificationScopeLogin, *state)
	if err != nil || len(methods) == 0 {
		if err == nil && migration != nil {
			// The rewrite is written only after a verification, so a login that
			// no longer requires one cannot carry it.
			return nil, ErrVerificationUnavailable
		}
		return nil, err
	}
	available := false
	for _, method := range methods {
		available = available || method.Available
	}
	if !available {
		return nil, ErrVerificationUnavailable
	}
	phonePending := model.PhoneProofPending(state.Phone, state.PhoneVerifiedAt)
	payload := loginFlowPayload{AuthVersion: state.AuthVersion, LoginMethod: loginMethod}
	if migration != nil {
		payload.PendingGitHubID, payload.PendingGitHubLegacyID = migration.GitHubID, migration.LegacyID
	}
	encoded, err := common.Marshal(payload)
	if err != nil {
		return nil, err
	}
	expiresAt := time.Now().Add(LoginVerificationTTL)
	token, _, err := model.CreateAuthFlow(model.AuthFlowCreate{
		Purpose: model.AuthFlowPurposeLoginVerification, UserId: user.Id,
		Payload: string(encoded), ExpiresAt: expiresAt,
	})
	if err != nil {
		return nil, err
	}
	return &LoginChallenge{RequireVerification: true, FlowToken: token, ExpiresAt: expiresAt.Unix(), Methods: methods, PhonePending: phonePending}, nil
}

// StartLoginPhoneVerification opens the phone stage of a sign-in that needs no
// second-factor challenge, or whose second factor was the sign-in itself
// (factorMethod, a Passkey sign-in). It returns nil when the account needs no
// phone proof. authVersion is the account version the sign-in authenticated,
// or 0 for the current one. The code is sent with SendLoginPhoneCode.
func StartLoginPhoneVerification(user *model.User, authVersion int64, loginMethod string, factorMethod string) (*LoginChallenge, error) {
	if user == nil || user.Id <= 0 || loginMethod == "" {
		return nil, model.ErrAuthFlowInvalid
	}
	state, err := model.GetUserVerificationState(user.Id)
	if err != nil {
		return nil, err
	}
	if state.Status != common.UserStatusEnabled || (authVersion > 0 && state.AuthVersion != authVersion) {
		return nil, model.ErrUserSessionInactive
	}
	if !model.PhoneProofPending(state.Phone, state.PhoneVerifiedAt) {
		return nil, nil
	}
	payload := loginFlowPayload{AuthVersion: state.AuthVersion, LoginMethod: loginMethod, Phone: state.Phone, FactorMethod: factorMethod}
	encoded, err := common.Marshal(payload)
	if err != nil {
		return nil, err
	}
	expiresAt := loginPhoneStageExpiry()
	token, _, err := model.CreateAuthFlow(model.AuthFlowCreate{
		Purpose: model.AuthFlowPurposeLoginVerification, UserId: user.Id,
		Payload: string(encoded), ExpiresAt: expiresAt,
	})
	if err != nil {
		return nil, err
	}
	return loginPhoneChallenge(token, expiresAt, state.Phone), nil
}

// loginPhoneStageExpiry leaves the phone stage open at least as long as a code
// lives.
func loginPhoneStageExpiry() time.Time {
	return time.Now().Add(max(LoginVerificationTTL, time.Duration(common.PhoneVerificationCodeValidMinutes)*time.Minute))
}

func loginPhoneChallenge(token string, expiresAt time.Time, phone string) *LoginChallenge {
	lastDigits := phone
	if len(lastDigits) > loginPhoneLastDigits {
		lastDigits = lastDigits[len(lastDigits)-loginPhoneLastDigits:]
	}
	return &LoginChallenge{
		RequireVerification: true, FlowToken: token, ExpiresAt: expiresAt.Unix(),
		Methods: []VerificationMethodOption{{Method: VerificationMethodPhone, Available: true}},
		Phone:   &LoginPhoneChallenge{LastDigits: lastDigits, CodeLength: common.PhoneVerificationCodeLength, ResendAfter: common.PhoneVerificationResendSeconds},
	}
}

// SendLoginPhoneCode sends a code for an open phone stage to the account's
// number. When the requester states no language, the account's saved one is
// used.
func SendLoginPhoneCode(ctx context.Context, token string, client PhoneCodeClient) (*PhoneCodeSent, error) {
	verification, err := RequireLoginVerification(token, VerificationMethodPhone)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(client.Language) == "" {
		if user, err := model.GetUserById(verification.State.UserID, false); err == nil {
			client.Language = user.GetSetting().Language
		}
	}
	return SendPhoneCode(ctx, model.PhoneCodePurposeLogin, model.LoginPhoneCodeSlot(verification.Flow.Id), verification.payload.Phone, client)
}

// AbandonLoginVerification ends a sign-in whose phone code could not be sent.
func AbandonLoginVerification(token string) {
	_, _ = model.ConsumeAuthFlow(token, model.AuthFlowMatch{Purpose: model.AuthFlowPurposeLoginVerification})
}

// VerifyLoginPhoneCode checks the code of an open phone stage, then proves the
// number and makes the session in one transaction, and uses the code up. A
// wrong code counts a try. factorMethod is the second factor completed before
// the phone stage, if any.
func VerifyLoginPhoneCode(ctx context.Context, token, code, ip, userAgent string) (bundle *AuthBundle, migration *LegacyGitHubMigration, factorMethod string, err error) {
	verification, err := RequireLoginVerification(token, VerificationMethodPhone)
	if err != nil {
		return nil, nil, "", err
	}
	slot := model.LoginPhoneCodeSlot(verification.Flow.Id)
	if err := model.CheckPhoneCode(ctx, slot, verification.payload.Phone, code); err != nil {
		return nil, nil, "", err
	}
	bundle, migration, _, err = CompleteLoginVerification(token, verification, VerificationMethodPhone, ip, userAgent)
	if err != nil {
		return nil, nil, "", err
	}
	model.ConsumePhoneCode(ctx, slot, verification.payload.Phone, code)
	return bundle, migration, verification.payload.FactorMethod, nil
}

func RequireLoginVerification(token, method string) (*LoginVerification, error) {
	flow, err := model.GetAuthFlow(token, model.AuthFlowMatch{Purpose: model.AuthFlowPurposeLoginVerification})
	if err != nil {
		return nil, err
	}
	var payload loginFlowPayload
	if err := common.UnmarshalJsonStr(flow.Payload, &payload); err != nil || payload.AuthVersion <= 0 || payload.LoginMethod == "" {
		return nil, model.ErrAuthFlowInvalid
	}
	state, err := model.GetUserVerificationState(flow.UserId)
	if err != nil {
		return nil, err
	}
	if state.Status != common.UserStatusEnabled || state.AuthVersion != payload.AuthVersion {
		return nil, model.ErrUserSessionInactive
	}
	if err := requireLoginVerificationMethod(state, payload, method); err != nil {
		return nil, err
	}
	return &LoginVerification{Flow: flow, State: state, payload: payload}, nil
}

func requireLoginVerificationMethod(state *model.UserVerificationState, payload loginFlowPayload, method string) error {
	if payload.Phone != "" {
		if method != VerificationMethodPhone {
			return ErrProofMethod
		}
		if !common.PhoneVerificationEnabled {
			return model.ErrPhoneVerificationDisabled
		}
		// The number must still be the one the code went to and not yet
		// proved, and an account with a second factor must have passed it.
		if state.Phone != payload.Phone || state.PhoneVerifiedAt != 0 || ((state.HasTwoFA || state.HasPasskey) && payload.FactorMethod == "") {
			return model.ErrAuthFlowInvalid
		}
		return nil
	}
	if method == VerificationMethodPhone {
		return ErrProofMethod
	}
	methods, err := securityVerificationPolicy(VerificationScopeLogin, *state)
	if err != nil {
		return err
	}
	for _, option := range methods {
		if option.Method != method {
			continue
		}
		if !option.Available {
			return ErrVerificationUnavailable
		}
		return nil
	}
	return ErrProofMethod
}

// VerifyLoginCode checks a two-factor code. next is the phone stage when the
// account's number must still be proved; bundle is nil then.
func VerifyLoginCode(token, code, ip, userAgent string) (*AuthBundle, *LegacyGitHubMigration, *LoginChallenge, error) {
	verification, err := RequireLoginVerification(token, VerificationMethodTwoFA)
	if err != nil {
		return nil, nil, nil, err
	}
	twoFA, err := model.GetTwoFAByUserId(verification.State.UserID)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := VerifyTwoFactorCode(twoFA, code); err != nil {
		return nil, nil, nil, err
	}
	return CompleteLoginVerification(token, verification, VerificationMethodTwoFA, ip, userAgent)
}

// CompleteLoginVerification must only run after a concrete factor ceremony.
// Recheck the bound version and method while consuming the flow and creating the
// session atomically; a different request cannot reuse this authorization. The
// returned migration is non-nil when the flow's pending GitHub binding rewrite
// was written together with the session. When the account's phone number must
// still be proved, a second factor opens the phone stage instead of a session
// and next describes it; the phone stage proves the number in the transaction
// that makes the session.
func CompleteLoginVerification(token string, verification *LoginVerification, method, ip, userAgent string) (bundle *AuthBundle, migration *LegacyGitHubMigration, next *LoginChallenge, err error) {
	if verification == nil || verification.Flow == nil || verification.State == nil {
		return nil, nil, nil, model.ErrAuthFlowInvalid
	}
	if method != VerificationMethodPhone && model.PhoneProofPending(verification.State.Phone, verification.State.PhoneVerifiedAt) {
		next, err = advanceLoginToPhone(token, verification, method)
		return nil, nil, next, err
	}
	session, refreshSecret, err := newLoginSession(verification.State.UserID, verification.payload.AuthVersion, verification.payload.LoginMethod, ip, userAgent)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := model.CreateUserSessionFromLoginFlow(token, session, func(tx *gorm.DB, flow *model.AuthFlow, state *model.UserVerificationState) error {
		var payload loginFlowPayload
		if flow.Id != verification.Flow.Id || common.UnmarshalJsonStr(flow.Payload, &payload) != nil || payload != verification.payload {
			return model.ErrAuthFlowInvalid
		}
		if err := requireLoginVerificationMethod(state, payload, method); err != nil {
			return err
		}
		if method == VerificationMethodPhone {
			if err := model.MarkPhoneNumberProvedWithTx(tx, state.UserID, payload.Phone); err != nil {
				return err
			}
		} else if model.PhoneProofPending(state.Phone, state.PhoneVerifiedAt) {
			// The number changed or the switch was turned on meanwhile.
			return model.ErrAuthFlowInvalid
		}
		if payload.PendingGitHubID == "" {
			return nil
		}
		// A binding that was relinked while the challenge was open is left as it
		// is and the login continues without the rewrite.
		written, err := model.MigrateLegacyGitHubBindingWithTx(tx, state.UserID, payload.PendingGitHubLegacyID, payload.PendingGitHubID)
		if err != nil {
			return err
		}
		if written {
			migration = &LegacyGitHubMigration{GitHubID: payload.PendingGitHubID, LegacyID: payload.PendingGitHubLegacyID}
		}
		return nil
	}); err != nil {
		return nil, nil, nil, err
	}
	bundle, err = issueAuthBundle(session, session.SID+"."+refreshSecret, true)
	if err != nil {
		_, _ = model.RevokeUserSession(session.UserID, session.SID, "token_issue_failed")
		return nil, nil, nil, err
	}
	return bundle, migration, nil, nil
}

// advanceLoginToPhone consumes a completed second-factor stage and opens the
// phone stage of the same sign-in, carrying the pending GitHub binding rewrite.
func advanceLoginToPhone(token string, verification *LoginVerification, method string) (*LoginChallenge, error) {
	expiresAt := loginPhoneStageExpiry()
	var phone string
	nextToken, err := model.AdvanceLoginFlow(token, verification.State.UserID, expiresAt, func(flow *model.AuthFlow, state *model.UserVerificationState) (string, error) {
		var payload loginFlowPayload
		if flow.Id != verification.Flow.Id || common.UnmarshalJsonStr(flow.Payload, &payload) != nil || payload != verification.payload {
			return "", model.ErrAuthFlowInvalid
		}
		if state.AuthVersion != payload.AuthVersion {
			return "", model.ErrUserSessionInactive
		}
		if err := requireLoginVerificationMethod(state, payload, method); err != nil {
			return "", err
		}
		if !model.PhoneProofPending(state.Phone, state.PhoneVerifiedAt) {
			return "", model.ErrAuthFlowInvalid
		}
		phone = state.Phone
		payload.Phone, payload.FactorMethod = state.Phone, method
		encoded, err := common.Marshal(payload)
		return string(encoded), err
	})
	if err != nil {
		return nil, err
	}
	return loginPhoneChallenge(nextToken, expiresAt, phone), nil
}
