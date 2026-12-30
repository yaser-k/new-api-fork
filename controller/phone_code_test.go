package controller_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	phoneCodeSecret              = "phone-code-test-secret"
	phoneCodeDisabledMessage     = "Phone number verification is not enabled"
	phoneCodeMissingMessage      = "Phone number verification is enabled, please enter the code sent to your phone number"
	phoneCodeIncorrectMessage    = "The code sent to your phone number is incorrect"
	phoneCodeVoidMessage         = "The code sent to your phone number has expired or is no longer valid. Request a new code."
	phoneCodeTriesMessage        = "Too many incorrect codes. Request a new code."
	phoneCodeNumberLimitMessage  = "This phone number has reached today's limit of verification codes. Try again tomorrow."
	phoneCodeAddressLimitMessage = "Too many verification codes were requested from your network. Try again later."
	phoneCodeDailyLimitMessage   = "Today's limit of verification codes has been reached. Try again tomorrow."
	phoneCodeSendFailedMessage   = "The verification code could not be sent to your phone number. Try again later."
	phoneCodeWaitMessageKey      = "Please wait {{seconds}} seconds before requesting another verification code."
	phoneCodeProofMethodMessage  = "This verification method is not allowed for this action."
)

var phoneCodeStores = []string{"memory", "redis"}

// phoneCodeSender stands in for the program that delivers the codes: it
// records every request and answers with status after delay.
type phoneCodeSender struct {
	server   *httptest.Server
	mu       sync.Mutex
	received []phoneCodeDelivery
	status   int
	delay    time.Duration
	// asked, when set, runs on each request before the sender answers.
	asked func()
}

type phoneCodeDelivery struct {
	method, contentType, timestamp, signature string
	body                                      []byte
	fields                                    map[string]any
}

func newPhoneCodeSender(t *testing.T) *phoneCodeSender {
	t.Helper()
	sender := &phoneCodeSender{status: http.StatusOK}
	sender.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		delivery := phoneCodeDelivery{
			method: request.Method, contentType: request.Header.Get("Content-Type"),
			timestamp: request.Header.Get("X-Phone-Code-Timestamp"), signature: request.Header.Get("X-Phone-Code-Signature"),
			body: body,
		}
		_ = common.Unmarshal(body, &delivery.fields)
		sender.mu.Lock()
		sender.received = append(sender.received, delivery)
		status, delay, asked := sender.status, sender.delay, sender.asked
		sender.mu.Unlock()
		if asked != nil {
			asked()
		}
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-request.Context().Done():
			}
		}
		writer.WriteHeader(status)
	}))
	t.Cleanup(sender.server.Close)
	return sender
}

func (sender *phoneCodeSender) answer(status int, delay time.Duration) {
	sender.mu.Lock()
	defer sender.mu.Unlock()
	sender.status, sender.delay = status, delay
}

func (sender *phoneCodeSender) deliveries() []phoneCodeDelivery {
	sender.mu.Lock()
	defer sender.mu.Unlock()
	return slices.Clone(sender.received)
}

// lastCode is the code of the last request the sender received.
func (sender *phoneCodeSender) lastCode(t *testing.T) string {
	t.Helper()
	deliveries := sender.deliveries()
	require.NotEmpty(t, deliveries, "the sender received no code")
	code, _ := deliveries[len(deliveries)-1].fields["code"].(string)
	require.Regexp(t, `^[0-9]{6}$`, code)
	return code
}

// phoneCodeClock moves the time the code store sees: the memory store reads
// it, and miniredis is moved with it.
type phoneCodeClock struct {
	mu    sync.Mutex
	now   time.Time
	redis *miniredis.Miniredis
}

func (clock *phoneCodeClock) read() time.Time {
	clock.mu.Lock()
	defer clock.mu.Unlock()
	return clock.now
}

func (clock *phoneCodeClock) advance(duration time.Duration) {
	clock.mu.Lock()
	clock.now = clock.now.Add(duration)
	clock.mu.Unlock()
	if clock.redis != nil {
		clock.redis.FastForward(duration)
	}
}

// usePhoneCodes turns phone verification on with the trunk format, the
// sender and the store ("memory" or "redis", a fresh miniredis).
func usePhoneCodes(t *testing.T, store string, sender *phoneCodeSender) *phoneCodeClock {
	t.Helper()
	clock := &phoneCodeClock{now: time.Now()}
	model.ResetPhoneCodesForTest(clock.read)
	t.Cleanup(func() { model.ResetPhoneCodesForTest(nil) })
	if store == "redis" {
		clock.redis = miniredis.RunT(t)
		client := redis.NewClient(&redis.Options{Addr: clock.redis.Addr()})
		previousEnabled, previousClient := common.RedisEnabled, common.RDB
		common.RedisEnabled, common.RDB = true, client
		t.Cleanup(func() {
			_ = client.Close()
			common.RedisEnabled, common.RDB = previousEnabled, previousClient
		})
	}
	requirePhoneNumbers(t, phoneTrunkFormat)
	setPhoneOptions(t, map[string]string{
		"PhoneVerificationEnabled": "true", "PhoneVerificationSendURL": sender.server.URL + "/send", "PhoneVerificationSendSecret": phoneCodeSecret,
		"PhoneVerificationCodeLength": "6", "PhoneVerificationCodeValidMinutes": "5", "PhoneVerificationMaxAttempts": "5",
		"PhoneVerificationResendSeconds": "60", "PhoneVerificationNumberDailyLimit": "5", "PhoneVerificationAddressHourlyLimit": "10",
		"PhoneVerificationDailyLimit": "0",
	})
	return clock
}

var phoneCodeAddressCounter atomic.Int64

// newPhoneCodeAddress is a client address no other request of the run used,
// so the per-address limits of one test do not reach another.
func newPhoneCodeAddress() string {
	n := phoneCodeAddressCounter.Add(1)
	return fmt.Sprintf("10.%d.%d.%d", (n>>16)&255, (n>>8)&255, n&255)
}

func phoneCodeRequest(t *testing.T, engine *gin.Engine, method, path, bearer, address string, body any) phoneResponse {
	t.Helper()
	encoded, err := common.Marshal(body)
	require.NoError(t, err)
	request := httptest.NewRequest(method, path, strings.NewReader(string(encoded)))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Forwarded-For", address)
	if bearer != "" {
		request.Header.Set("Authorization", "Bearer "+bearer)
	}
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	var result phoneResponse
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result), response.Body.String())
	return result
}

func requestPhoneCode(t *testing.T, engine *gin.Engine, phone, address string) phoneResponse {
	t.Helper()
	return phoneCodeRequest(t, engine, http.MethodPost, "/api/verification/phone", "", address, map[string]any{"phone": phone})
}

func phoneVerifiedAt(t *testing.T, username string) int64 {
	t.Helper()
	var verifiedAt int64
	require.NoError(t, model.DB.Unscoped().Table("users").Where("username = ?", username).Select("phone_verified_at").Scan(&verifiedAt).Error)
	return verifiedAt
}

func activePhoneTestSessions(t *testing.T, userId int) int64 {
	t.Helper()
	count, err := model.CountActiveUserSessions(userId, time.Now().Unix())
	require.NoError(t, err)
	return count
}

func assertPhoneCodeRefusal(t *testing.T, result phoneResponse, message string, context ...any) {
	t.Helper()
	assert.False(t, result.Success, context...)
	assert.Equal(t, message, result.Message, context...)
}

func TestPhoneCodeSwitchOffKeepsRegistrationAndSignInUnchanged(t *testing.T) {
	fixture := setupPhoneTest(t)
	sender := newPhoneCodeSender(t)
	requirePhoneNumbers(t, phoneTrunkFormat)
	setPhoneOptions(t, map[string]string{"PhoneVerificationSendURL": sender.server.URL, "PhoneVerificationSendSecret": phoneCodeSecret})

	// The new routes answer nothing but "not enabled".
	for _, path := range []string{"/api/verification/phone", "/api/user/login/phone/resend"} {
		for range 3 {
			result := phoneCodeRequest(t, fixture.engine, http.MethodPost, path, "", "192.0.2.10", map[string]any{"phone": "07911 123456", "flow_token": "anything"})
			assertPhoneCodeRefusal(t, result, phoneCodeDisabledMessage, path)
		}
	}
	status := fixture.request(t, http.MethodGet, "/api/status", "", nil)
	require.True(t, status.Success)
	for _, key := range []string{"phone_verification", "register_phone_verification", "phone_code_length", "phone_code_resend_seconds"} {
		assert.NotContains(t, status.Data, key)
	}

	// Registration takes the number without a code and leaves it unproved.
	result := fixture.register(t, "off-holder", map[string]any{"phone": "07911 123456"})
	require.True(t, result.Success, result.Message)
	assert.Zero(t, phoneVerifiedAt(t, "off-holder"))

	// Sign-in makes the session at once, and the verify route keeps refusing
	// the phone method as before.
	login := fixture.request(t, http.MethodPost, "/api/user/login", "", map[string]any{"username": "off-holder", "password": phoneTestPassword})
	require.True(t, login.Success, login.Message)
	assert.NotEmpty(t, login.Data["access_token"])
	assert.NotContains(t, login.Data, "require_verification")
	verify := fixture.request(t, http.MethodPost, "/api/user/login/verify", "", map[string]any{"flow_token": "anything", "method": "phone", "code": "123456"})
	assertPhoneCodeRefusal(t, verify, phoneCodeProofMethodMessage)
	assert.Empty(t, sender.deliveries(), "nothing is sent while the switch is off")
}

func TestPhoneCodeRegistrationSendsTheSignedRequestAndProvesTheNumber(t *testing.T) {
	for _, store := range phoneCodeStores {
		t.Run(store, func(t *testing.T) {
			fixture := setupPhoneTest(t)
			sender := newPhoneCodeSender(t)
			usePhoneCodes(t, store, sender)

			status := fixture.request(t, http.MethodGet, "/api/status", "", nil)
			require.True(t, status.Success)
			assert.Equal(t, true, status.Data["register_phone_verification"])
			assert.EqualValues(t, 6, status.Data["phone_code_length"])
			assert.EqualValues(t, 60, status.Data["phone_code_resend_seconds"])

			before := time.Now().Unix()
			sent := phoneCodeRequest(t, fixture.engine, http.MethodPost, "/api/verification/phone", "", newPhoneCodeAddress(), map[string]any{"phone": "07911 123456", "language": "fa"})
			require.True(t, sent.Success, sent.Message)
			assert.EqualValues(t, 60, sent.Data["resend_after"])
			assert.EqualValues(t, 300, sent.Data["expires_in"])
			assert.EqualValues(t, 6, sent.Data["code_length"])

			deliveries := sender.deliveries()
			require.Len(t, deliveries, 1)
			delivery := deliveries[0]
			assert.Equal(t, http.MethodPost, delivery.method)
			assert.Equal(t, "application/json", delivery.contentType)
			timestamp, err := strconv.ParseInt(delivery.timestamp, 10, 64)
			require.NoError(t, err, delivery.timestamp)
			assert.Regexp(t, `^[0-9]+$`, delivery.timestamp)
			assert.GreaterOrEqual(t, timestamp, before)
			assert.LessOrEqual(t, timestamp, time.Now().Unix())
			mac := hmac.New(sha256.New, []byte(phoneCodeSecret))
			mac.Write([]byte(delivery.timestamp + "." + string(delivery.body)))
			assert.Equal(t, "sha256="+hex.EncodeToString(mac.Sum(nil)), delivery.signature, "the signature covers the timestamp, a full stop and the body bytes")
			keys := make([]string, 0, len(delivery.fields))
			for key := range delivery.fields {
				keys = append(keys, key)
			}
			slices.Sort(keys)
			assert.Equal(t, []string{"code", "language", "phone", "phone_national", "purpose", "request_id"}, keys)
			assert.Regexp(t, `^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`, delivery.fields["request_id"])
			assert.Equal(t, "register", delivery.fields["purpose"])
			assert.Equal(t, "+447911123456", delivery.fields["phone"])
			assert.Equal(t, "07911123456", delivery.fields["phone_national"])
			assert.Equal(t, "fa", delivery.fields["language"])
			code := sender.lastCode(t)
			assert.NotContains(t, string(delivery.body), phoneCodeSecret)

			// The code proves the number; any decimal script and spacing reads.
			persianCode := strings.Map(func(r rune) rune { return '۰' + (r - '0') }, code[:3]) + " " + code[3:]
			result := fixture.register(t, "proved", map[string]any{"phone": "+44 7911 123456", "phone_verification_code": persianCode})
			require.True(t, result.Success, result.Message)
			proved := phoneVerifiedAt(t, "proved")
			assert.GreaterOrEqual(t, proved, before)

			// A replayed code finds nothing.
			result = fixture.register(t, "replayed", map[string]any{"phone": "+44 7911 123456", "phone_verification_code": code})
			assertPhoneCodeRefusal(t, result, phoneCodeVoidMessage)
			assert.Zero(t, countUsersNamed(t, "replayed"))
			// The number is now held, so no code is sent to it for a sign-up.
			result = requestPhoneCode(t, fixture.engine, "07911 123456", newPhoneCodeAddress())
			assertPhoneCodeRefusal(t, result, phoneTakenMessage)
			assert.Len(t, sender.deliveries(), 1)
		})
	}
}

func TestPhoneCodeRegistrationRefusesEachCaseWithItsMessage(t *testing.T) {
	for _, store := range phoneCodeStores {
		t.Run(store, func(t *testing.T) {
			fixture := setupPhoneTest(t)
			sender := newPhoneCodeSender(t)
			clock := usePhoneCodes(t, store, sender)
			register := func(username, phone string, code any) phoneResponse {
				extra := map[string]any{"phone": phone}
				if code != nil {
					extra["phone_verification_code"] = code
				}
				return fixture.register(t, username, extra)
			}

			// Without a code, with a wrong one, and after a refusal for another
			// reason, the right code still proves the number.
			require.True(t, requestPhoneCode(t, fixture.engine, "07911 100001", newPhoneCodeAddress()).Success)
			code := sender.lastCode(t)
			assertPhoneCodeRefusal(t, register("first", "07911 100001", nil), phoneCodeMissingMessage, "no code")
			assertPhoneCodeRefusal(t, register("first", "07911 100001", " "), phoneCodeMissingMessage, "blank code")
			wrong := fmt.Sprintf("%06d", (mustAtoi(t, code)+1)%1000000)
			assertPhoneCodeRefusal(t, register("first", "07911 100001", wrong), phoneCodeIncorrectMessage, "wrong code")
			taken := fixture.register(t, "phone-admin", map[string]any{"phone": "07911 100001", "phone_verification_code": code})
			assertPhoneCodeRefusal(t, taken, "Username already exists or has been deleted", "a refusal for another reason")
			require.True(t, register("first", "07911 100001", code).Success)
			assert.NotZero(t, phoneVerifiedAt(t, "first"))

			// A code for one number does not prove another.
			require.True(t, requestPhoneCode(t, fixture.engine, "07911 100002", newPhoneCodeAddress()).Success)
			otherCode := sender.lastCode(t)
			assertPhoneCodeRefusal(t, register("second", "07911 100003", otherCode), phoneCodeVoidMessage, "no code sent to this number")

			// Each wrong code counts a try; the fifth voids the code.
			for try := 1; try <= 5; try++ {
				message := phoneCodeIncorrectMessage
				if try == 5 {
					message = phoneCodeTriesMessage
				}
				assertPhoneCodeRefusal(t, register("second", "07911 100002", "000000x"), message, "try %d", try)
			}
			assertPhoneCodeRefusal(t, register("second", "07911 100002", otherCode), phoneCodeVoidMessage, "after too many tries")

			// A new code waits for the resend wait, then replaces the old one.
			result := requestPhoneCode(t, fixture.engine, "07911 100002", newPhoneCodeAddress())
			assertPhoneCodeRefusal(t, result, "Please wait 60 seconds before requesting another verification code.", "resend too soon")
			assert.Equal(t, phoneCodeWaitMessageKey, result.MessageKey)
			clock.advance(61 * time.Second)
			require.True(t, requestPhoneCode(t, fixture.engine, "07911 100002", newPhoneCodeAddress()).Success)
			newCode := sender.lastCode(t)
			// An expired code is refused like a void one.
			clock.advance(5*time.Minute + time.Second)
			assertPhoneCodeRefusal(t, register("second", "07911 100002", newCode), phoneCodeVoidMessage, "expired")
			assert.Zero(t, countUsersNamed(t, "second"))
		})
	}
}

func mustAtoi(t *testing.T, value string) int {
	t.Helper()
	number, err := strconv.Atoi(value)
	require.NoError(t, err)
	return number
}

func TestPhoneCodeLimitsAndFailedSendsRefuseWithTheirMessages(t *testing.T) {
	for _, store := range phoneCodeStores {
		t.Run(store, func(t *testing.T) {
			fixture := setupPhoneTest(t)
			sender := newPhoneCodeSender(t)
			clock := usePhoneCodes(t, store, sender)

			// No address set: nothing is sent and nothing is counted.
			setPhoneOptions(t, map[string]string{"PhoneVerificationSendURL": ""})
			assertPhoneCodeRefusal(t, requestPhoneCode(t, fixture.engine, "07911 200001", newPhoneCodeAddress()), phoneCodeSendFailedMessage, "no address")
			setPhoneOptions(t, map[string]string{"PhoneVerificationSendURL": sender.server.URL, "PhoneVerificationSendSecret": ""})
			assertPhoneCodeRefusal(t, requestPhoneCode(t, fixture.engine, "07911 200001", newPhoneCodeAddress()), phoneCodeSendFailedMessage, "no secret")
			assert.Empty(t, sender.deliveries())
			setPhoneOptions(t, map[string]string{"PhoneVerificationSendSecret": phoneCodeSecret})

			// A sender that refuses the request did not take the code: the request
			// is refused, no code is kept, and the next request may send at once.
			sender.answer(http.StatusBadRequest, 0)
			assertPhoneCodeRefusal(t, requestPhoneCode(t, fixture.engine, "07911 200001", newPhoneCodeAddress()), phoneCodeSendFailedMessage, "sender 400")
			failedCode := sender.lastCode(t)
			sender.answer(http.StatusUnauthorized, 0)
			assertPhoneCodeRefusal(t, requestPhoneCode(t, fixture.engine, "07911 200001", newPhoneCodeAddress()), phoneCodeSendFailedMessage, "sender 401")
			sender.answer(http.StatusOK, 0)
			require.True(t, requestPhoneCode(t, fixture.engine, "07911 200001", newPhoneCodeAddress()).Success)
			sentCode := sender.lastCode(t)
			if failedCode != sentCode {
				result := fixture.register(t, "voided", map[string]any{"phone": "07911 200001", "phone_verification_code": failedCode})
				assertPhoneCodeRefusal(t, result, phoneCodeIncorrectMessage, "the code of a failed send")
			}
			// A resend that fails leaves the code sent before it.
			clock.advance(61 * time.Second)
			sender.answer(http.StatusBadRequest, 0)
			assertPhoneCodeRefusal(t, requestPhoneCode(t, fixture.engine, "07911 200001", newPhoneCodeAddress()), phoneCodeSendFailedMessage, "failed resend")
			sender.answer(http.StatusOK, 0)
			kept := fixture.register(t, "kept", map[string]any{"phone": "07911 200001", "phone_verification_code": sentCode})
			require.True(t, kept.Success, kept.Message)

			// Per number the codes the sender refused do not count: they give
			// theirs back.
			setPhoneOptions(t, map[string]string{"PhoneVerificationNumberDailyLimit": "2"})
			sender.answer(http.StatusBadRequest, 0)
			for range 3 {
				assertPhoneCodeRefusal(t, requestPhoneCode(t, fixture.engine, "07911 200010", newPhoneCodeAddress()), phoneCodeSendFailedMessage, "outage")
			}
			sender.answer(http.StatusOK, 0)
			require.True(t, requestPhoneCode(t, fixture.engine, "07911 200010", newPhoneCodeAddress()).Success)
			clock.advance(61 * time.Second)
			require.True(t, requestPhoneCode(t, fixture.engine, "07911 200010", newPhoneCodeAddress()).Success)
			clock.advance(61 * time.Second)
			assertPhoneCodeRefusal(t, requestPhoneCode(t, fixture.engine, "07911 200010", newPhoneCodeAddress()), phoneCodeNumberLimitMessage, "per number")
			count := len(sender.deliveries())

			// Per client address, an IPv6 client by its /64 network.
			setPhoneOptions(t, map[string]string{"PhoneVerificationAddressHourlyLimit": "1"})
			address := newPhoneCodeAddress()
			require.True(t, requestPhoneCode(t, fixture.engine, "07911 200002", address).Success)
			assertPhoneCodeRefusal(t, requestPhoneCode(t, fixture.engine, "07911 200003", address), phoneCodeAddressLimitMessage, "per address")
			network := phoneCodeAddressCounter.Add(1)
			require.True(t, requestPhoneCode(t, fixture.engine, "07911 200006", fmt.Sprintf("2001:db8:%x:1::10", network)).Success)
			assertPhoneCodeRefusal(t, requestPhoneCode(t, fixture.engine, "07911 200007", fmt.Sprintf("2001:db8:%x:1::20", network)), phoneCodeAddressLimitMessage, "another address of the /64")
			require.True(t, requestPhoneCode(t, fixture.engine, "07911 200007", fmt.Sprintf("2001:db8:%x:2::10", network)).Success, "another /64")

			// For the whole site, a day.
			setPhoneOptions(t, map[string]string{"PhoneVerificationDailyLimit": "1", "PhoneVerificationAddressHourlyLimit": "10"})
			clock.advance(24 * time.Hour)
			require.True(t, requestPhoneCode(t, fixture.engine, "07911 200004", newPhoneCodeAddress()).Success)
			assertPhoneCodeRefusal(t, requestPhoneCode(t, fixture.engine, "07911 200005", newPhoneCodeAddress()), phoneCodeDailyLimitMessage, "daily cap")
			assert.Len(t, sender.deliveries(), count+4, "a refused request sends nothing")
		})
	}
}

// A send the sender did not take is not counted against the client's address
// or the day: once the sender takes codes again, a client that tried through
// the failure is not refused by those limits.
func TestPhoneCodeFailedSendsDoNotUseTheAddressOrDailyLimit(t *testing.T) {
	const limit = 2
	cases := []struct {
		name, option string
		address      func(network int64, index int) string
	}{
		// The address limit counts an IPv6 client by its /64, while the route's
		// own limit of requests counts each address.
		{"client address", "PhoneVerificationAddressHourlyLimit", func(network int64, index int) string {
			return fmt.Sprintf("2001:db8:%x:1::%x", network, index+1)
		}},
		{"day", "PhoneVerificationDailyLimit", func(int64, int) string { return newPhoneCodeAddress() }},
	}
	for _, store := range phoneCodeStores {
		for _, tc := range cases {
			t.Run(store+"/"+tc.name, func(t *testing.T) {
				fixture := setupPhoneTest(t)
				sender := newPhoneCodeSender(t)
				usePhoneCodes(t, store, sender)
				setPhoneOptions(t, map[string]string{tc.option: strconv.Itoa(limit)})
				network := phoneCodeAddressCounter.Add(1)

				sender.answer(http.StatusBadRequest, 0)
				for index := range limit {
					assertPhoneCodeRefusal(t, requestPhoneCode(t, fixture.engine, "07911 210001", tc.address(network, index)), phoneCodeSendFailedMessage, "sender refusing", index)
				}
				sender.answer(http.StatusOK, 0)
				result := requestPhoneCode(t, fixture.engine, "07911 210001", tc.address(network, limit))

				assert.True(t, result.Success, "refused with %q", result.Message)
				assert.Len(t, sender.deliveries(), limit+1)
			})
		}
	}
}

// A store that fails while a failed send gives its counts back changes
// nothing in the answer: the client is told the code could not be sent.
func TestPhoneCodeStoreFailureDuringTheGiveBackKeepsTheAnswer(t *testing.T) {
	fixture := setupPhoneTest(t)
	sender := newPhoneCodeSender(t)
	clock := usePhoneCodes(t, "redis", sender)
	sender.answer(http.StatusBadRequest, 0)
	sender.mu.Lock()
	sender.asked = func() { clock.redis.SetError("store unavailable") }
	sender.mu.Unlock()

	result := requestPhoneCode(t, fixture.engine, "07911 210002", newPhoneCodeAddress())
	clock.redis.SetError("")

	assertPhoneCodeRefusal(t, result, phoneCodeSendFailedMessage)
}

// A sender that does not answer in time may have passed the code on: the
// request is refused and the code is void, and the send keeps its wait and
// its counts.
func TestPhoneCodeSenderTimeoutRefusesTheRequestAndKeepsItsCounts(t *testing.T) {
	for _, store := range phoneCodeStores {
		t.Run(store, func(t *testing.T) {
			fixture := setupPhoneTest(t)
			sender := newPhoneCodeSender(t)
			clock := usePhoneCodes(t, store, sender)
			setPhoneOptions(t, map[string]string{"PhoneVerificationNumberDailyLimit": "1"})
			sender.answer(http.StatusOK, 7*time.Second)

			result := requestPhoneCode(t, fixture.engine, "07911 300001", newPhoneCodeAddress())
			assertPhoneCodeRefusal(t, result, phoneCodeSendFailedMessage)
			require.Len(t, sender.deliveries(), 1)
			code := sender.lastCode(t)
			sender.answer(http.StatusOK, 0)
			register := fixture.register(t, "timed-out", map[string]any{"phone": "07911 300001", "phone_verification_code": code})
			assertPhoneCodeRefusal(t, register, phoneCodeVoidMessage, "the code of a timed-out send is void")

			again := requestPhoneCode(t, fixture.engine, "07911 300001", newPhoneCodeAddress())
			assert.False(t, again.Success)
			assert.Equal(t, phoneCodeWaitMessageKey, again.MessageKey, "the wait stands")
			clock.advance(61 * time.Second)
			assertPhoneCodeRefusal(t, requestPhoneCode(t, fixture.engine, "07911 300001", newPhoneCodeAddress()), phoneCodeNumberLimitMessage, "the count stands")
			assert.Len(t, sender.deliveries(), 1)
		})
	}
}

// A failed send keeps its wait and its counts unless the sender surely did
// not take the code: it refused the request, or nothing listens at the send
// address.
func TestPhoneCodeFailedSendKeepsItsCountsUnlessTheSenderDidNotTakeTheCode(t *testing.T) {
	cases := []struct {
		name string
		// fail makes the first request for phone fail and returns how many
		// requests the sender received for it.
		fail  func(t *testing.T, fixture *phoneFixture, sender *phoneCodeSender, phone string) int
		keeps bool
	}{
		{"the sender answers 500", failPhoneCodeWithStatus(http.StatusInternalServerError), true},
		{"the sender answers 502", failPhoneCodeWithStatus(http.StatusBadGateway), true},
		{"the sender answers a redirect", failPhoneCodeWithStatus(http.StatusFound), true},
		{"the client goes while the sender works", func(t *testing.T, fixture *phoneFixture, sender *phoneCodeSender, phone string) int {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			sender.answer(http.StatusOK, 300*time.Millisecond)
			sender.mu.Lock()
			sender.asked = cancel
			sender.mu.Unlock()
			request := httptest.NewRequest(http.MethodPost, "/api/verification/phone", strings.NewReader(`{"phone":"`+phone+`"}`)).WithContext(ctx)
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("X-Forwarded-For", newPhoneCodeAddress())
			fixture.engine.ServeHTTP(httptest.NewRecorder(), request)
			sender.mu.Lock()
			sender.asked = nil
			sender.mu.Unlock()
			return 1
		}, true},
		{"the sender answers 400", failPhoneCodeWithStatus(http.StatusBadRequest), false},
		{"the sender answers 429", failPhoneCodeWithStatus(http.StatusTooManyRequests), false},
		{"nothing listens at the send address", func(t *testing.T, fixture *phoneFixture, sender *phoneCodeSender, phone string) int {
			closed := httptest.NewServer(http.NotFoundHandler())
			address := closed.URL
			closed.Close()
			setPhoneOptions(t, map[string]string{"PhoneVerificationSendURL": address + "/send"})
			assertPhoneCodeRefusal(t, requestPhoneCode(t, fixture.engine, phone, newPhoneCodeAddress()), phoneCodeSendFailedMessage)
			setPhoneOptions(t, map[string]string{"PhoneVerificationSendURL": sender.server.URL + "/send"})
			return 0
		}, false},
	}
	for _, store := range phoneCodeStores {
		for _, tc := range cases {
			t.Run(store+"/"+tc.name, func(t *testing.T) {
				fixture := setupPhoneTest(t)
				sender := newPhoneCodeSender(t)
				clock := usePhoneCodes(t, store, sender)
				setPhoneOptions(t, map[string]string{"PhoneVerificationNumberDailyLimit": "1"})
				const phone = "07911 220001"

				received := tc.fail(t, fixture, sender, phone)
				require.Len(t, sender.deliveries(), received)
				sender.answer(http.StatusOK, 0)
				next := requestPhoneCode(t, fixture.engine, phone, newPhoneCodeAddress())

				if !tc.keeps {
					assert.True(t, next.Success, "refused with %q", next.Message)
					assert.Len(t, sender.deliveries(), received+1)
					return
				}
				assert.False(t, next.Success)
				assert.Equal(t, phoneCodeWaitMessageKey, next.MessageKey, "the wait stands")
				clock.advance(61 * time.Second)
				assertPhoneCodeRefusal(t, requestPhoneCode(t, fixture.engine, phone, newPhoneCodeAddress()), phoneCodeNumberLimitMessage, "the count stands")
				assert.Len(t, sender.deliveries(), received, "no second code went to the number")
				// What the customer can do next is unchanged: another number's
				// code, and this number's once its counts run out.
				clock.advance(24 * time.Hour)
				assert.True(t, requestPhoneCode(t, fixture.engine, phone, newPhoneCodeAddress()).Success)
			})
		}
	}
}

// failPhoneCodeWithStatus makes the first request for a number fail with the
// sender answering status.
func failPhoneCodeWithStatus(status int) func(*testing.T, *phoneFixture, *phoneCodeSender, string) int {
	return func(t *testing.T, fixture *phoneFixture, sender *phoneCodeSender, phone string) int {
		sender.answer(status, 0)
		assertPhoneCodeRefusal(t, requestPhoneCode(t, fixture.engine, phone, newPhoneCodeAddress()), phoneCodeSendFailedMessage)
		return 1
	}
}

func TestPhoneCodeConcurrentRequestsMakeOneCodeAndTriesStayBounded(t *testing.T) {
	for _, store := range phoneCodeStores {
		t.Run(store, func(t *testing.T) {
			fixture := setupPhoneTest(t)
			sender := newPhoneCodeSender(t)
			usePhoneCodes(t, store, sender)

			const requests = 6
			results := make([]phoneResponse, requests)
			var wait sync.WaitGroup
			for index := range requests {
				address := newPhoneCodeAddress()
				wait.Go(func() { results[index] = requestPhoneCode(t, fixture.engine, "07911 400001", address) })
			}
			wait.Wait()
			sent := 0
			for _, result := range results {
				if result.Success {
					sent++
					continue
				}
				assert.Equal(t, phoneCodeWaitMessageKey, result.MessageKey, result.Message)
			}
			assert.Equal(t, 1, sent)
			require.Len(t, sender.deliveries(), 1)
			code := sender.lastCode(t)

			// Wrong codes at once compare no more codes than the tries allow.
			const guesses = 12
			messages := make([]string, guesses)
			for index := range guesses {
				wait.Go(func() {
					messages[index] = fixture.register(t, fmt.Sprintf("guess-%d", index), map[string]any{"phone": "07911 400001", "phone_verification_code": "x"}).Message
				})
			}
			wait.Wait()
			counts := map[string]int{}
			for _, message := range messages {
				counts[message]++
			}
			assert.Equal(t, map[string]int{phoneCodeIncorrectMessage: 4, phoneCodeTriesMessage: 1, phoneCodeVoidMessage: guesses - 5}, counts)
			result := fixture.register(t, "late", map[string]any{"phone": "07911 400001", "phone_verification_code": code})
			assertPhoneCodeRefusal(t, result, phoneCodeVoidMessage)
		})
	}
}

func TestPhoneCodeInvitedRegistrationFollowsTheSameRule(t *testing.T) {
	fixture := setupInvitationTest(t)
	sender := newPhoneCodeSender(t)
	usePhoneCodes(t, "memory", sender)
	setPhoneOptions(t, map[string]string{"RegisterEnabled": "false"})
	id, token := fixture.invite(t, invitationTestDefaultEmail, "en")

	// With registration closed only an open invitation gets a code.
	result := phoneCodeRequest(t, fixture.engine, http.MethodPost, "/api/verification/phone", "", newPhoneCodeAddress(), map[string]any{"phone": "07911 500001"})
	assertPhoneCodeRefusal(t, result, "New user registration has been disabled by administrator")
	result = phoneCodeRequest(t, fixture.engine, http.MethodPost, "/api/verification/phone", "", newPhoneCodeAddress(), map[string]any{"phone": "07911 500001", "invite_token": "unknown"})
	assertPhoneCodeRefusal(t, result, invitationInvalidMessage)
	assert.Empty(t, sender.deliveries())
	result = phoneCodeRequest(t, fixture.engine, http.MethodPost, "/api/verification/phone", "", newPhoneCodeAddress(), map[string]any{"phone": "07911 500001", "invite_token": token})
	require.True(t, result.Success, result.Message)
	code := sender.lastCode(t)

	body := map[string]any{"username": "invited", "password": invitationTestPassword, "invite_token": token, "phone": "07911 500001"}
	refused := fixture.register(t, body)
	assert.False(t, refused.Success)
	assert.Equal(t, phoneCodeMissingMessage, refused.Message)
	body["phone_verification_code"] = "000000"
	if code == "000000" {
		body["phone_verification_code"] = "111111"
	}
	refused = fixture.register(t, body)
	assert.Equal(t, phoneCodeIncorrectMessage, refused.Message)
	assert.Zero(t, countUsersWithEmail(t, invitationTestDefaultEmail))
	assert.Zero(t, invitationRow(t, id).UsedTime, "a refused sign-up leaves the invitation unused")

	body["phone_verification_code"] = code
	accepted := fixture.register(t, body)
	require.True(t, accepted.Success, accepted.Message)
	assert.NotZero(t, invitationRow(t, id).UsedTime)
	assert.NotZero(t, phoneVerifiedAt(t, "invited"))
}

func TestPhoneCodeSignInProvesAnUnprovedNumber(t *testing.T) {
	fixture := setupPhoneTest(t)
	sender := newPhoneCodeSender(t)
	clock := usePhoneCodes(t, "memory", sender)
	_, id := createPhoneTestSession(t, "unproved", common.RoleCommonUser)
	setStoredPhone(t, id, "+447911600089")
	_, plainId := createPhoneTestSession(t, "without-number", common.RoleCommonUser)
	login := func(username string) phoneResponse {
		return fixture.request(t, http.MethodPost, "/api/user/login", "", map[string]any{"username": username, "password": phoneTestPassword, "language": "fa"})
	}

	// An account without a number signs in unchanged.
	result := login("without-number")
	require.True(t, result.Success, result.Message)
	assert.NotEmpty(t, result.Data["access_token"])
	assert.EqualValues(t, 2, activePhoneTestSessions(t, plainId))

	// An account whose number is not proved is asked for the code first.
	result = login("unproved")
	require.True(t, result.Success, result.Message)
	assert.Equal(t, true, result.Data["require_verification"])
	assert.NotContains(t, result.Data, "access_token")
	assert.Equal(t, []any{map[string]any{"method": "phone", "available": true}}, result.Data["methods"])
	phone, _ := result.Data["phone"].(map[string]any)
	assert.Equal(t, map[string]any{"last_digits": "89", "code_length": float64(6), "resend_after": float64(60)}, phone)
	assert.NotContains(t, fmt.Sprint(result.Data), "7911600089")
	flowToken, _ := result.Data["flow_token"].(string)
	require.NotEmpty(t, flowToken)
	assert.EqualValues(t, 1, activePhoneTestSessions(t, id), "no session yet")
	deliveries := sender.deliveries()
	require.Len(t, deliveries, 1)
	assert.Equal(t, "login", deliveries[0].fields["purpose"])
	assert.Equal(t, "+447911600089", deliveries[0].fields["phone"])
	assert.Equal(t, "fa", deliveries[0].fields["language"])
	firstCode := sender.lastCode(t)

	// A resend waits for the resend wait and replaces the code.
	resend := phoneCodeRequest(t, fixture.engine, http.MethodPost, "/api/user/login/phone/resend", "", newPhoneCodeAddress(), map[string]any{"flow_token": flowToken})
	assert.Equal(t, phoneCodeWaitMessageKey, resend.MessageKey, resend.Message)
	clock.advance(61 * time.Second)
	resend = phoneCodeRequest(t, fixture.engine, http.MethodPost, "/api/user/login/phone/resend", "", newPhoneCodeAddress(), map[string]any{"flow_token": flowToken})
	require.True(t, resend.Success, resend.Message)
	code := sender.lastCode(t)

	verify := func(code string) phoneResponse {
		return fixture.request(t, http.MethodPost, "/api/user/login/verify", "", map[string]any{"flow_token": flowToken, "method": "phone", "code": code})
	}
	if firstCode != code {
		assertPhoneCodeRefusal(t, verify(firstCode), phoneCodeIncorrectMessage, "the replaced code")
	}
	// A second sign-in within the wait gets its own stage and no code; the code
	// sent for the first sign-in does not complete it.
	other := login("unproved")
	require.True(t, other.Success, other.Message)
	otherToken, _ := other.Data["flow_token"].(string)
	require.NotEmpty(t, otherToken)
	assert.NotEqual(t, flowToken, otherToken)
	otherPhone, _ := other.Data["phone"].(map[string]any)
	assert.Greater(t, otherPhone["resend_after"], float64(0))
	assert.Len(t, sender.deliveries(), 2, "no code is sent within the wait")
	crossed := fixture.request(t, http.MethodPost, "/api/user/login/verify", "", map[string]any{"flow_token": otherToken, "method": "phone", "code": code})
	assertPhoneCodeRefusal(t, crossed, phoneCodeVoidMessage, "a code of another sign-in")
	assert.Zero(t, phoneVerifiedAt(t, "unproved"))
	result = verify(code)
	require.True(t, result.Success, result.Message)
	assert.NotEmpty(t, result.Data["access_token"])
	assert.NotZero(t, phoneVerifiedAt(t, "unproved"))
	assert.EqualValues(t, 2, activePhoneTestSessions(t, id))
	assertPhoneCodeRefusal(t, verify(code), "Verification flow expired", "the flow is used up")

	// A proved number signs in without a code.
	result = login("unproved")
	require.True(t, result.Success, result.Message)
	assert.NotEmpty(t, result.Data["access_token"])
	assert.Len(t, sender.deliveries(), 2)
}

func TestPhoneCodeSignInIsRefusedWhenTheSendFails(t *testing.T) {
	fixture := setupPhoneTest(t)
	sender := newPhoneCodeSender(t)
	usePhoneCodes(t, "memory", sender)
	_, id := createPhoneTestSession(t, "unsent", common.RoleCommonUser)
	setStoredPhone(t, id, "+447911700001")

	sender.answer(http.StatusBadRequest, 0)
	result := fixture.request(t, http.MethodPost, "/api/user/login", "", map[string]any{"username": "unsent", "password": phoneTestPassword})
	assertPhoneCodeRefusal(t, result, phoneCodeSendFailedMessage)
	assert.Nil(t, result.Data)
	assert.EqualValues(t, 1, activePhoneTestSessions(t, id))
	var open int64
	require.NoError(t, model.DB.Model(&model.AuthFlow{}).Where("user_id = ? AND purpose = ? AND consumed_at IS NULL", id, model.AuthFlowPurposeLoginVerification).Count(&open).Error)
	assert.Zero(t, open, "the refused sign-in leaves no open flow")

	// The sender refused the code, which released the wait, so the next
	// sign-in sends at once.
	sender.answer(http.StatusOK, 0)
	result = fixture.request(t, http.MethodPost, "/api/user/login", "", map[string]any{"username": "unsent", "password": phoneTestPassword})
	require.True(t, result.Success, result.Message)
	assert.Equal(t, true, result.Data["require_verification"])
	assert.Len(t, sender.deliveries(), 2)
}

func TestPhoneCodeFollowsTheSecondFactorInOneSignIn(t *testing.T) {
	fixture := setupPhoneTest(t)
	sender := newPhoneCodeSender(t)
	usePhoneCodes(t, "memory", sender)
	_, id := createPhoneTestSession(t, "two-factor", common.RoleCommonUser)
	setStoredPhone(t, id, "+447911800042")
	factor := &model.TwoFA{UserId: id, Secret: "JBSWY3DPEHPK3PXP", IsEnabled: true}
	require.NoError(t, model.DB.Create(factor).Error)

	result := fixture.request(t, http.MethodPost, "/api/user/login", "", map[string]any{"username": "two-factor", "password": phoneTestPassword})
	require.True(t, result.Success, result.Message)
	assert.Equal(t, true, result.Data["phone_pending"])
	assert.Equal(t, []any{map[string]any{"method": "2fa", "available": true}}, result.Data["methods"])
	factorToken, _ := result.Data["flow_token"].(string)
	assert.Empty(t, sender.deliveries(), "no code before the second factor")
	// The phone code cannot stand in for the second factor.
	skipped := fixture.request(t, http.MethodPost, "/api/user/login/verify", "", map[string]any{"flow_token": factorToken, "method": "phone", "code": "123456"})
	assertPhoneCodeRefusal(t, skipped, phoneCodeProofMethodMessage)

	totpCode, err := totp.GenerateCode(factor.Secret, time.Now())
	require.NoError(t, err)
	result = fixture.request(t, http.MethodPost, "/api/user/login/verify", "", map[string]any{"flow_token": factorToken, "method": "2fa", "code": totpCode})
	require.True(t, result.Success, result.Message)
	assert.NotContains(t, result.Data, "access_token")
	assert.Equal(t, []any{map[string]any{"method": "phone", "available": true}}, result.Data["methods"])
	phoneToken, _ := result.Data["flow_token"].(string)
	require.NotEmpty(t, phoneToken)
	assert.NotEqual(t, factorToken, phoneToken)
	code := sender.lastCode(t)
	// The second factor's flow is used up and cannot open another stage.
	reused := fixture.request(t, http.MethodPost, "/api/user/login/verify", "", map[string]any{"flow_token": factorToken, "method": "2fa", "code": totpCode})
	assert.False(t, reused.Success)
	assert.Len(t, sender.deliveries(), 1)

	result = fixture.request(t, http.MethodPost, "/api/user/login/verify", "", map[string]any{"flow_token": phoneToken, "method": "phone", "code": code})
	require.True(t, result.Success, result.Message)
	assert.NotEmpty(t, result.Data["access_token"])
	assert.NotZero(t, phoneVerifiedAt(t, "two-factor"))
	assert.EqualValues(t, 2, activePhoneTestSessions(t, id))
}

func TestPhoneCodeProofFollowsTheNumberTheAdministratorSets(t *testing.T) {
	fixture := setupPhoneTest(t)
	sender := newPhoneCodeSender(t)
	usePhoneCodes(t, "memory", sender)
	token, id := createPhoneTestSession(t, "managed", common.RoleCommonUser)
	setStoredPhone(t, id, "+447911900001")
	prove := func() {
		require.NoError(t, model.DB.Table("users").Where("id = ?", id).Update("phone_verified_at", 1700000000).Error)
	}
	update := func(phone any) phoneResponse {
		body := map[string]any{"id": id, "username": "managed", "display_name": "managed", "group": "default", "phone": phone}
		return fixture.request(t, http.MethodPut, "/api/user/", fixture.adminToken, body)
	}

	prove()
	// The owner's own update changes neither the number nor its proof.
	result := fixture.request(t, http.MethodPut, "/api/user/self", token, map[string]any{"username": "managed", "display_name": "Owner", "phone": "07911 900002", "phone_verified_at": 0})
	require.True(t, result.Success, result.Message)
	stored, _ := storedPhone(t, "managed")
	assert.Equal(t, "+447911900001", stored)
	assert.EqualValues(t, 1700000000, phoneVerifiedAt(t, "managed"))
	require.NoError(t, model.DB.Table("users").Where("id = ?", id).Update("phone_verified_at", 0).Error)
	result = fixture.request(t, http.MethodPut, "/api/user/self", token, map[string]any{"username": "managed", "display_name": "Owner", "phone_verified_at": 1700000000})
	require.True(t, result.Success, result.Message)
	assert.Zero(t, phoneVerifiedAt(t, "managed"), "the owner cannot prove the number himself")

	// The administrator sending back the number as shown keeps the proof.
	prove()
	require.True(t, update("07911900001").Success)
	assert.EqualValues(t, 1700000000, phoneVerifiedAt(t, "managed"))
	read := fixture.request(t, http.MethodGet, fmt.Sprintf("/api/user/%d", id), fixture.adminToken, nil)
	require.True(t, read.Success, read.Message)
	assert.EqualValues(t, 1700000000, read.Data["phone_verified_at"])
	// Another number is not proved.
	require.True(t, update("07911 900003").Success)
	assert.Zero(t, phoneVerifiedAt(t, "managed"))
	read = fixture.request(t, http.MethodGet, fmt.Sprintf("/api/user/%d", id), fixture.adminToken, nil)
	assert.NotContains(t, read.Data, "phone_verified_at")
	// Clearing the number clears the proof.
	prove()
	require.True(t, update("").Success)
	_, hasPhone := storedPhone(t, "managed")
	assert.False(t, hasPhone)
	assert.Zero(t, phoneVerifiedAt(t, "managed"))

	// The next sign-in asks for a code again.
	require.True(t, update("07911 900004").Success)
	login := fixture.request(t, http.MethodPost, "/api/user/login", "", map[string]any{"username": "managed", "password": phoneTestPassword})
	require.True(t, login.Success, login.Message)
	assert.Equal(t, true, login.Data["require_verification"])
}

func TestPhoneCodeOptionsAreValidatedAndTheSecretStaysOnTheServer(t *testing.T) {
	fixture := setupPhoneTest(t)
	sender := newPhoneCodeSender(t)
	usePhoneCodes(t, "memory", sender)
	rootToken, _ := createPhoneTestSession(t, "phone-root", common.RoleRootUser)
	const rangeMessage = "{{key}} must be a whole number from {{min}} to {{max}}"
	const clearMessage = "Turn phone number verification off before clearing the code send address or the signing secret."
	const enableMessage = "Cannot enable phone number verification. Enter the code send address and the signing secret first."
	for _, test := range []struct {
		key, value, message string
	}{
		{"PhoneVerificationCodeLength", "3", rangeMessage},
		{"PhoneVerificationCodeLength", "11", rangeMessage},
		{"PhoneVerificationCodeLength", "six", rangeMessage},
		{"PhoneVerificationCodeLength", "8", ""},
		{"PhoneVerificationCodeValidMinutes", "0", rangeMessage},
		{"PhoneVerificationCodeValidMinutes", "10", ""},
		{"PhoneVerificationMaxAttempts", "0", rangeMessage},
		{"PhoneVerificationResendSeconds", "5", rangeMessage},
		{"PhoneVerificationNumberDailyLimit", "0", rangeMessage},
		{"PhoneVerificationAddressHourlyLimit", "0", rangeMessage},
		{"PhoneVerificationDailyLimit", "-1", rangeMessage},
		{"PhoneVerificationDailyLimit", "0", ""},
		{"PhoneVerificationSendURL", "ftp://127.0.0.1/send", "The send address must be an http or https URL"},
		{"PhoneVerificationSendURL", "/send", "The send address must be an http or https URL"},
		{"PhoneVerificationSendURL", "http://127.0.0.1:9000/send", ""},
		// While the switch is on its address and secret stay set, and it turns on
		// only with both.
		{"PhoneVerificationSendURL", "", clearMessage},
		{"PhoneVerificationSendSecret", "", clearMessage},
		{"PhoneVerificationSendSecret", "another-secret-value", ""},
		{"PhoneVerificationEnabled", "false", ""},
		{"PhoneVerificationSendURL", "", ""},
		{"PhoneVerificationEnabled", "true", enableMessage},
		{"PhoneVerificationSendURL", "http://127.0.0.1:9000/send", ""},
		{"PhoneVerificationEnabled", "true", ""},
	} {
		result := fixture.request(t, http.MethodPut, "/api/option/", rootToken, map[string]any{"key": test.key, "value": test.value})
		if test.message == "" {
			assert.True(t, result.Success, "%s=%q: %s", test.key, test.value, result.Message)
			continue
		}
		assert.False(t, result.Success, "%s=%q", test.key, test.value)
		assert.Equal(t, test.message, result.MessageKey, "%s=%q", test.key, test.value)
	}

	request := httptest.NewRequest(http.MethodGet, "/api/option/", nil)
	request.Header.Set("Authorization", "Bearer "+rootToken)
	response := httptest.NewRecorder()
	fixture.engine.ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code)
	assert.NotContains(t, response.Body.String(), "another-secret-value")
	var options struct {
		Data []struct{ Key, Value string } `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &options))
	values := map[string]string{}
	for _, option := range options.Data {
		values[option.Key] = option.Value
	}
	assert.NotContains(t, values, "PhoneVerificationSendSecret")
	assert.Equal(t, "true", values["PhoneVerificationSendSecretConfigured"])
	assert.Equal(t, "true", values["PhoneVerificationEnabled"])
	assert.Equal(t, "8", values["PhoneVerificationCodeLength"], "a valid value is saved")
	assert.Equal(t, "10", values["PhoneVerificationCodeValidMinutes"])
	result := fixture.request(t, http.MethodPut, "/api/option/", rootToken, map[string]any{"key": "PhoneVerificationSendSecretConfigured", "value": "false"})
	assert.False(t, result.Success, "the flag is not an option")

	status := httptest.NewRecorder()
	fixture.engine.ServeHTTP(status, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	assert.NotContains(t, status.Body.String(), "another-secret-value")
	assert.NotContains(t, status.Body.String(), "PhoneVerificationSend")
	assert.NotContains(t, status.Body.String(), "send_secret")
}
