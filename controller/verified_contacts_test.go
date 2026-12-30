package controller_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	verifyBothMessage  = "Verify your email address and phone number before paying"
	verifyEmailMessage = "Verify your email address before paying"
	verifyPhoneMessage = "Verify your phone number before paying"
	phoneProvedMessage = "The phone number of this account is already verified"
)

// paymentStartRoutes are the routes that start a payment for a top-up or a
// plan.
var paymentStartRoutes = []string{
	"/api/user/pay", "/api/user/stripe/pay", "/api/user/creem/pay", "/api/user/waffo/pay", "/api/user/waffo-pancake/pay",
	"/api/subscription/balance/pay", "/api/subscription/epay/pay", "/api/subscription/stripe/pay", "/api/subscription/creem/pay", "/api/subscription/waffo-pancake/pay",
}

type contactsUser struct {
	id       int
	bearer   string
	identity service.AuthIdentity
}

func createContactsUser(t *testing.T, name, email, phone string, phoneVerifiedAt int64) contactsUser {
	t.Helper()
	bearer, id := createPhoneTestSession(t, name, common.RoleCommonUser)
	values := map[string]any{"email": email, "phone_verified_at": phoneVerifiedAt}
	if phone != "" {
		values["phone"] = phone
	}
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", id).Updates(values).Error)
	identity, err := service.ParseAccessToken(bearer)
	require.NoError(t, err)
	return contactsUser{id: id, bearer: bearer, identity: identity}
}

func storedContacts(t *testing.T, id int) model.UserContacts {
	t.Helper()
	contacts, err := model.GetUserContacts(id)
	require.NoError(t, err)
	return *contacts
}

func requireVerifiedContacts(t *testing.T, email, phone string) {
	t.Helper()
	setPhoneOptions(t, map[string]string{"payment_setting.verified_email_required": email, "payment_setting.verified_phone_required": phone})
}

func contactsRequest(t *testing.T, engine *gin.Engine, path string, user contactsUser, proof string, body map[string]any) []byte {
	t.Helper()
	encoded, err := common.Marshal(body)
	require.NoError(t, err)
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(encoded)))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+user.bearer)
	// The code routes take a few requests per client address.
	request.Header.Set("X-Forwarded-For", newPhoneCodeAddress())
	request.Header.Set("X-Security-Proof", proof)
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	return response.Body.Bytes()
}

// startPayment asks for an empty order, which no payment route accepts.
func startPayment(t *testing.T, engine *gin.Engine, route string, user contactsUser) map[string]any {
	t.Helper()
	answer := contactsRequest(t, engine, route, user, "", map[string]any{})
	var result map[string]any
	require.NoError(t, common.Unmarshal(answer, &result), string(answer))
	return result
}

func bindPhoneRequest(t *testing.T, engine *gin.Engine, step string, user contactsUser, proof string, body map[string]any) phoneResponse {
	t.Helper()
	answer := contactsRequest(t, engine, "/api/user/phone/bind"+step, user, proof, body)
	var result phoneResponse
	require.NoError(t, common.Unmarshal(answer, &result), string(answer))
	return result
}

// wrongContactCode changes the last digit of a code.
func wrongContactCode(code string) string {
	last := code[len(code)-1]
	return code[:len(code)-1] + string('0'+(last-'0'+1)%10)
}

func phoneProof(t *testing.T, user contactsUser, phone string) string {
	t.Helper()
	operation, err := service.PhoneBindingOperation(phone)
	require.NoError(t, err)
	binding, err := service.BindVerificationOperation(operation)
	require.NoError(t, err)
	proof, _, err := service.IssueSecurityProof(user.identity, service.VerificationMethodPassword, binding)
	require.NoError(t, err)
	return proof
}

func TestPaymentsWaitForVerifiedContacts(t *testing.T) {
	fixture := setupPhoneTest(t)
	for index, tc := range []struct {
		name                 string
		needEmail, needPhone string
		email, phone         string
		verifiedAt           int64
		message              string
		missing              []any
	}{
		{name: "nothing is asked for", needEmail: "false", needPhone: "false"},
		{name: "both are missing", needEmail: "true", needPhone: "true", message: verifyBothMessage, missing: []any{"email", "phone"}},
		{name: "a number that is not proved", needEmail: "true", needPhone: "true", email: "a@example.com", phone: "+447911000003", message: verifyPhoneMessage, missing: []any{"phone"}},
		{name: "no email address", needEmail: "true", needPhone: "true", phone: "+447911000004", verifiedAt: 1, message: verifyEmailMessage, missing: []any{"email"}},
		{name: "both are verified", needEmail: "true", needPhone: "true", email: "b@example.com", phone: "+447911000005", verifiedAt: 1},
		{name: "only the email address is asked for", needEmail: "true", needPhone: "false", email: "c@example.com"},
		{name: "only the phone number is asked for", needEmail: "false", needPhone: "true", phone: "+447911000007", verifiedAt: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requireVerifiedContacts(t, tc.needEmail, tc.needPhone)
			status := fixture.request(t, http.MethodGet, "/api/status", "", nil)
			assert.Equal(t, tc.needEmail == "true", status.Data["verified_email_required"])
			assert.Equal(t, tc.needPhone == "true", status.Data["verified_phone_required"])

			user := createContactsUser(t, fmt.Sprintf("buyer-%d", index), tc.email, tc.phone, tc.verifiedAt)
			for _, route := range paymentStartRoutes {
				refusal := startPayment(t, fixture.engine, route, user)
				if tc.missing == nil {
					// The request reaches the payment itself, which refuses the empty order.
					assert.NotEqual(t, "verified_contacts_required", refusal["code"], route)
					continue
				}
				assert.Equal(t, false, refusal["success"], route)
				assert.Equal(t, "verified_contacts_required", refusal["code"], route)
				assert.Equal(t, tc.message, refusal["message_key"], route)
				assert.Equal(t, tc.missing, refusal["missing"], route)
			}
			// A voucher is not a payment.
			assert.NotEqual(t, "verified_contacts_required", startPayment(t, fixture.engine, "/api/user/topup", user)["code"])
		})
	}
}

func TestSignedInUserProvesThePhoneNumberTheAccountHolds(t *testing.T) {
	for _, store := range phoneCodeStores {
		t.Run(store, func(t *testing.T) {
			fixture := setupPhoneTest(t)
			sender := newPhoneCodeSender(t)
			clock := usePhoneCodes(t, store, sender)
			requireVerifiedContacts(t, "true", "true")
			user := createContactsUser(t, "holder", "holder@example.com", "+447911123456", 0)
			other := createContactsUser(t, "other", "other@example.com", "+447911654321", 0)

			// Another number is not taken in place of the one the account holds.
			started := bindPhoneRequest(t, fixture.engine, "/start", user, "", map[string]any{"phone": "07911 999999", "language": "fa"})
			require.True(t, started.Success, started.Message)
			assert.Equal(t, "07911123456", started.Data["phone"])
			assert.EqualValues(t, 6, started.Data["code_length"])
			assert.EqualValues(t, 60, started.Data["resend_after"])
			require.Len(t, sender.deliveries(), 1)
			assert.Equal(t, "+447911123456", sender.deliveries()[0].fields["phone"])
			assert.Equal(t, "register", sender.deliveries()[0].fields["purpose"])
			code := sender.lastCode(t)
			flow := started.Data["flow_token"]

			assertPhoneCodeRefusal(t, bindPhoneRequest(t, fixture.engine, "", user, "", map[string]any{"flow_token": flow, "code": wrongContactCode(code)}), phoneCodeIncorrectMessage)
			assert.False(t, bindPhoneRequest(t, fixture.engine, "", other, "", map[string]any{"flow_token": flow, "code": code}).Success, "the verification is its user's alone")
			assert.Zero(t, storedContacts(t, user.id).PhoneVerifiedAt)
			assert.Equal(t, verifyPhoneMessage, startPayment(t, fixture.engine, "/api/user/pay", user)["message_key"])

			// Started again within the wait, the code on its way stays good.
			again := bindPhoneRequest(t, fixture.engine, "/start", user, "", map[string]any{})
			require.True(t, again.Success, again.Message)
			assert.Len(t, sender.deliveries(), 1)
			assert.Contains(t, bindPhoneRequest(t, fixture.engine, "/resend", user, "", map[string]any{"flow_token": again.Data["flow_token"]}).Message, "Please wait")

			// A new code after the wait voids the first one.
			clock.advance(61 * time.Second)
			require.True(t, bindPhoneRequest(t, fixture.engine, "/resend", user, "", map[string]any{"flow_token": again.Data["flow_token"]}).Success)
			require.Len(t, sender.deliveries(), 2)
			finished := bindPhoneRequest(t, fixture.engine, "", user, "", map[string]any{"flow_token": again.Data["flow_token"], "code": sender.lastCode(t)})
			require.True(t, finished.Success, finished.Message)
			contacts := storedContacts(t, user.id)
			assert.Equal(t, "+447911123456", contacts.Phone)
			assert.True(t, contacts.PhoneVerified())
			assert.NotEqual(t, "verified_contacts_required", startPayment(t, fixture.engine, "/api/user/pay", user)["code"])
			self := fixture.request(t, http.MethodGet, "/api/user/self", user.bearer, nil)
			assert.EqualValues(t, contacts.PhoneVerifiedAt, self.Data["phone_verified_at"])

			assertPhoneCodeRefusal(t, bindPhoneRequest(t, fixture.engine, "/start", user, "", map[string]any{}), phoneProvedMessage)
			assert.False(t, bindPhoneRequest(t, fixture.engine, "", user, "", map[string]any{"flow_token": flow, "code": code}).Success)

			// The code of a sign-in cannot be entered here, so the start waits
			// for one of its own.
			_, err := service.SendPhoneCode(t.Context(), model.PhoneCodePurposeLogin, model.LoginPhoneCodeSlot(1), "+447911654321", service.PhoneCodeClient{Address: newPhoneCodeAddress()})
			require.NoError(t, err)
			waiting := bindPhoneRequest(t, fixture.engine, "/start", other, "", map[string]any{})
			assert.False(t, waiting.Success)
			assert.Contains(t, waiting.Message, "Please wait")
			clock.advance(61 * time.Second)
			assert.True(t, bindPhoneRequest(t, fixture.engine, "/start", other, "", map[string]any{}).Success)
		})
	}
}

func TestSignedInUserAddsAPhoneNumberWithASecurityProof(t *testing.T) {
	fixture := setupPhoneTest(t)
	sender := newPhoneCodeSender(t)
	usePhoneCodes(t, "memory", sender)
	user := createContactsUser(t, "adder", "", "", 0)
	createContactsUser(t, "taken", "", "+447911000001", 1)

	assertPhoneCodeRefusal(t, bindPhoneRequest(t, fixture.engine, "/start", user, "", map[string]any{"phone": ""}), phoneRequiredMessage)
	assertPhoneCodeRefusal(t, bindPhoneRequest(t, fixture.engine, "/start", user, "", map[string]any{"phone": "07911 000001"}), phoneTakenMessage)
	withoutProof := bindPhoneRequest(t, fixture.engine, "/start", user, "", map[string]any{"phone": "07911 000002"})
	assertPhoneCodeRefusal(t, withoutProof, "Additional verification required")
	otherNumber := bindPhoneRequest(t, fixture.engine, "/start", user, phoneProof(t, user, "+447911000009"), map[string]any{"phone": "07911 000002"})
	assert.False(t, otherNumber.Success, "a proof is for one number")
	assert.Empty(t, sender.deliveries())

	started := bindPhoneRequest(t, fixture.engine, "/start", user, phoneProof(t, user, "07911 000002"), map[string]any{"phone": "+44 7911 000002"})
	require.True(t, started.Success, started.Message)
	finish := map[string]any{"flow_token": started.Data["flow_token"], "code": sender.lastCode(t)}

	// The number is taken by another account before the code comes back.
	rival := createContactsUser(t, "rival", "", "+447911000002", 0)
	assertPhoneCodeRefusal(t, bindPhoneRequest(t, fixture.engine, "", user, "", finish), phoneTakenMessage)
	assert.Empty(t, storedContacts(t, user.id).Phone)
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", rival.id).Update("phone", nil).Error)

	finished := bindPhoneRequest(t, fixture.engine, "", user, "", finish)
	require.True(t, finished.Success, finished.Message)
	contacts := storedContacts(t, user.id)
	assert.Equal(t, "+447911000002", contacts.Phone)
	assert.True(t, contacts.PhoneVerified())
	assert.False(t, bindPhoneRequest(t, fixture.engine, "", user, "", finish).Success, "a verification ends once")
}

func TestPhoneBindingEndsWhenItsCodeCannotBeSentOrTheSwitchIsOff(t *testing.T) {
	fixture := setupPhoneTest(t)
	sender := newPhoneCodeSender(t)
	usePhoneCodes(t, "memory", sender)
	user := createContactsUser(t, "holder", "", "+447911123456", 0)

	sender.answer(http.StatusBadGateway, 0)
	assertPhoneCodeRefusal(t, bindPhoneRequest(t, fixture.engine, "/start", user, "", map[string]any{}), phoneCodeSendFailedMessage)
	var open int64
	require.NoError(t, model.DB.Model(&model.AuthFlow{}).Where("purpose = ? AND consumed_at IS NULL", model.AuthFlowPurposePhoneBinding).Count(&open).Error)
	assert.Zero(t, open)

	sender.answer(http.StatusOK, 0)
	started := bindPhoneRequest(t, fixture.engine, "/start", user, "", map[string]any{})
	require.True(t, started.Success, started.Message)
	setPhoneOptions(t, map[string]string{"PhoneVerificationEnabled": "false"})
	for _, step := range []string{"/start", "/resend", ""} {
		result := bindPhoneRequest(t, fixture.engine, step, user, "", map[string]any{"flow_token": started.Data["flow_token"], "code": sender.lastCode(t)})
		assertPhoneCodeRefusal(t, result, phoneCodeDisabledMessage, step)
	}
	assert.Zero(t, storedContacts(t, user.id).PhoneVerifiedAt)
}
