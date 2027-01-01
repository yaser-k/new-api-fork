package model

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"math/big"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/QuantumNous/new-api/common"

	"github.com/go-redis/redis/v8"
	"gorm.io/gorm"
)

// A phone code proves a number: it is sent to the number and the number counts
// as proved when it comes back (users.phone_verified_at, Unix seconds, 0 while
// not proved). A code is kept in a slot for one number in the normal form, as
// a keyed hash, with its wrong tries; it is single use. Before a code is sent,
// one atomic step checks the wait before a new code for the number and the
// limits per number, per client address and for the whole site, and counts the
// send; the code is kept once the sender accepted it, and a send that did not
// reach the sender gives every count back. The codes and counters live in
// Redis when Redis is enabled, so all instances share them, and in this
// process otherwise.

// The purposes a code is sent for. A code is kept in a slot: the purpose for
// a sign-up, and the purpose with the phone stage's flow for a sign-in, so a
// code sent for one sign-in completes no other.
const (
	PhoneCodePurposeRegister = "register"
	PhoneCodePurposeLogin    = "login"
)

// LoginPhoneCodeSlot is the slot of the code for one sign-in's phone stage.
func LoginPhoneCodeSlot(flowID int64) string {
	return PhoneCodePurposeLogin + ":" + strconv.FormatInt(flowID, 10)
}

// The refusals are web console messages, so the API answers them as they are.
var (
	ErrPhoneVerificationDisabled = common.NewMessage("Phone number verification is not enabled")
	ErrPhoneCodeMissing          = common.NewMessage("Phone number verification is enabled, please enter the code sent to your phone number")
	ErrPhoneCodeIncorrect        = common.NewMessage("The code sent to your phone number is incorrect")
	ErrPhoneCodeVoid             = common.NewMessage("The code sent to your phone number has expired or is no longer valid. Request a new code.")
	ErrPhoneCodeTooManyTries     = common.NewMessage("Too many incorrect codes. Request a new code.")
	ErrPhoneCodeNumberLimit      = common.NewMessage("This phone number has reached today's limit of verification codes. Try again tomorrow.")
	ErrPhoneCodeAddressLimit     = common.NewMessage("Too many verification codes were requested from your network. Try again later.")
	ErrPhoneCodeDailyLimit       = common.NewMessage("Today's limit of verification codes has been reached. Try again tomorrow.")
	ErrPhoneCodeSendFailed       = common.NewMessage("The verification code could not be sent to your phone number. Try again later.")
	ErrPhoneCodeUnavailable      = common.NewMessage("Phone number verification is temporarily unavailable. Try again later.")
)

// PhoneCodeWaitError refuses a code requested before the wait after the last
// one has passed.
type PhoneCodeWaitError struct {
	Seconds int64
}

func (e *PhoneCodeWaitError) Error() string {
	return e.Message().Error()
}

// Message is the web console message for the wait, shared with the email code.
func (e *PhoneCodeWaitError) Message() *common.Message {
	return common.NewMessage("Please wait {{seconds}} seconds before requesting another verification code.", map[string]any{"seconds": e.Seconds})
}

const (
	phoneCodeNumberWindow  = 24 * time.Hour
	phoneCodeAddressWindow = time.Hour
	phoneCodeDayRetention  = 48 * time.Hour
	phoneCodeRedisPrefix   = "phoneCode:v1:"
	phoneCodeMemorySweep   = 4096
)

// phoneVerificationIntOptions maps each whole-number option to its variable
// and the values it accepts.
func phoneVerificationIntOptions() map[string]*int {
	return map[string]*int{
		"PhoneVerificationCodeLength":         &common.PhoneVerificationCodeLength,
		"PhoneVerificationCodeValidMinutes":   &common.PhoneVerificationCodeValidMinutes,
		"PhoneVerificationMaxAttempts":        &common.PhoneVerificationMaxAttempts,
		"PhoneVerificationResendSeconds":      &common.PhoneVerificationResendSeconds,
		"PhoneVerificationNumberDailyLimit":   &common.PhoneVerificationNumberDailyLimit,
		"PhoneVerificationAddressHourlyLimit": &common.PhoneVerificationAddressHourlyLimit,
		"PhoneVerificationDailyLimit":         &common.PhoneVerificationDailyLimit,
	}
}

var phoneVerificationOptionRanges = map[string][2]int{
	"PhoneVerificationCodeLength":         {4, 10},
	"PhoneVerificationCodeValidMinutes":   {1, 60},
	"PhoneVerificationMaxAttempts":        {1, 20},
	"PhoneVerificationResendSeconds":      {10, 3600},
	"PhoneVerificationNumberDailyLimit":   {1, 1000},
	"PhoneVerificationAddressHourlyLimit": {1, 100000},
	"PhoneVerificationDailyLimit":         {0, 100000000},
}

// ValidatePhoneVerificationOption refuses a value of a phone verification
// option the code could not use. The send address may be empty (no code can
// be sent then) or an http or https URL.
func ValidatePhoneVerificationOption(key string, value string) error {
	if key == "PhoneVerificationSendURL" {
		if value == "" {
			return nil
		}
		parsed, err := url.Parse(value)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil {
			return common.NewMessage("The send address must be an http or https URL")
		}
		return nil
	}
	bounds, ok := phoneVerificationOptionRanges[key]
	if !ok {
		return nil
	}
	number, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || number < bounds[0] || number > bounds[1] {
		return common.NewMessage("{{key}} must be a whole number from {{min}} to {{max}}", map[string]any{"key": key, "min": bounds[0], "max": bounds[1]})
	}
	return nil
}

// PhoneProofPending reports whether the switch is on and the account holds a
// number that is not proved.
func PhoneProofPending(phone string, verifiedAt int64) bool {
	return common.PhoneVerificationEnabled && phone != "" && verifiedAt == 0
}

// MarkPhoneNumberProvedWithTx proves the account's number when it is still
// phone; it fails when the number changed meanwhile.
func MarkPhoneNumberProvedWithTx(tx *gorm.DB, userID int, phone string) error {
	result := tx.Model(&User{}).Where("id = ? AND phone = ?", userID, phone).Update("phone_verified_at", time.Now().Unix())
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrAuthFlowInvalid
	}
	return nil
}

// ReadPhoneCode turns a code as a person writes it into ASCII digits. Digits of
// any Unicode decimal script are digits; spaces, hyphens and direction marks
// are dropped. ok is false when anything else is written.
func ReadPhoneCode(raw string) (code string, ok bool) {
	var digits strings.Builder
	for _, r := range raw {
		switch {
		case unicode.IsDigit(r):
			digits.WriteByte('0' + decimalDigitValue(r))
		case unicode.IsSpace(r), unicode.Is(unicode.Pd, r), unicode.Is(unicode.Bidi_Control, r):
		default:
			return "", false
		}
	}
	return digits.String(), true
}

// PhoneCodeReservation is a send ReservePhoneCode counted. It keeps the keys
// the send was counted under, the day of its own clock reading included, for
// ReleasePhoneCode.
type PhoneCodeReservation struct {
	keys phoneCodeReservation
}

// ReservePhoneCode counts a send to phone from address, or refuses it: with a
// *PhoneCodeWaitError while the last code for the number is younger than the
// resend wait, with the limit's message when a limit is reached, or with
// ErrPhoneCodeUnavailable when the store fails. Of requests at once for one
// number exactly one passes. An IPv6 client counts by its /64 network, which a
// single client can hold whole.
func ReservePhoneCode(ctx context.Context, phone string, address string) (*PhoneCodeReservation, error) {
	reservation := phoneCodeReservation{
		wait:          phoneCodeRedisPrefix + "wait:" + phone,
		number:        phoneCodeRedisPrefix + "number:" + phone,
		address:       phoneCodeRedisPrefix + "address:" + phoneCodeAddress(address),
		day:           phoneCodeRedisPrefix + "day:" + phoneCodeClock().UTC().Format("20060102"),
		waitFor:       time.Duration(common.PhoneVerificationResendSeconds) * time.Second,
		numberLimit:   common.PhoneVerificationNumberDailyLimit,
		addressLimit:  common.PhoneVerificationAddressHourlyLimit,
		dayLimit:      common.PhoneVerificationDailyLimit,
		numberWindow:  phoneCodeNumberWindow,
		addressWindow: phoneCodeAddressWindow,
		dayWindow:     phoneCodeDayRetention,
	}
	refusal, remaining, err := currentPhoneCodeStore().reserve(ctx, reservation)
	if err != nil {
		common.SysError(common.LogText("phone code store failed: %s", err.Error()))
		return nil, ErrPhoneCodeUnavailable
	}
	switch refusal {
	case phoneCodeWait:
		return nil, &PhoneCodeWaitError{Seconds: max(1, int64((remaining+time.Second-1)/time.Second))}
	case phoneCodeOverNumber:
		return nil, ErrPhoneCodeNumberLimit
	case phoneCodeOverAddress:
		return nil, ErrPhoneCodeAddressLimit
	case phoneCodeOverDay:
		return nil, ErrPhoneCodeDailyLimit
	}
	return &PhoneCodeReservation{keys: reservation}, nil
}

// NewPhoneCode makes the digits of a code from a cryptographic source.
func NewPhoneCode() (string, error) {
	length := min(max(common.PhoneVerificationCodeLength, 4), 10)
	var code strings.Builder
	for range length {
		digit, err := rand.Int(rand.Reader, big.NewInt(10))
		if err != nil {
			return "", fmt.Errorf("generate phone code: %w", err)
		}
		code.WriteByte('0' + byte(digit.Int64()))
	}
	return code.String(), nil
}

// StorePhoneCode keeps code in slot for phone, replacing the one kept there
// before. It is called once the code was sent, so a send that fails leaves
// the previous code in place.
func StorePhoneCode(ctx context.Context, slot string, phone string, code string) error {
	life := time.Duration(max(common.PhoneVerificationCodeValidMinutes, 1)) * time.Minute
	if err := currentPhoneCodeStore().put(ctx, phoneCodeKey(slot, phone), phoneCodeHash(slot, phone, code), life); err != nil {
		common.SysError(common.LogText("phone code store failed: %s", err.Error()))
		return ErrPhoneCodeUnavailable
	}
	return nil
}

// ReleasePhoneCode drops the wait reservation started, so the next request for
// the number may send at once. A code that did not reach the sender (sent
// false) also gives back every count the reservation took, in one step of the
// store: the number's, the client address's and the day's, under the keys it
// counted them, so after midnight the day it was counted on. A code the sender
// accepted (sent true) keeps its counts, also when it cannot be kept. A store
// failure is logged and changes nothing for the caller.
func ReleasePhoneCode(ctx context.Context, reservation *PhoneCodeReservation, sent bool) {
	var counters []string
	if !sent {
		counters = []string{reservation.keys.number, reservation.keys.address, reservation.keys.day}
	}
	if err := currentPhoneCodeStore().release(ctx, reservation.keys.wait, counters...); err != nil {
		common.SysError(common.LogText("phone code store failed: %s", err.Error()))
	}
}

// phoneCodeAddress is the key a client address counts under: the address, or
// for IPv6 its /64 network.
func phoneCodeAddress(address string) string {
	ip, err := netip.ParseAddr(address)
	if err != nil || ip.Unmap().Is4() {
		return address
	}
	prefix, err := ip.Prefix(64)
	if err != nil {
		return address
	}
	return prefix.String()
}

// CheckPhoneCode compares raw with the live code in slot for phone without
// using it up. A wrong code counts a try, and the try that reaches the limit
// voids the code. Every check takes a try before the comparison and gives it
// back when the code matches, so checks at once cannot compare more codes than
// the limit allows.
func CheckPhoneCode(ctx context.Context, slot string, phone string, raw string) error {
	if strings.TrimSpace(raw) == "" {
		return ErrPhoneCodeMissing
	}
	code, readable := ReadPhoneCode(raw)
	key := phoneCodeKey(slot, phone)
	store := currentPhoneCodeStore()
	maxTries := max(common.PhoneVerificationMaxAttempts, 1)
	stored, tries, live, err := store.takeTry(ctx, key, maxTries)
	if err != nil {
		common.SysError(common.LogText("phone code store failed: %s", err.Error()))
		return ErrPhoneCodeUnavailable
	}
	if !live {
		return ErrPhoneCodeVoid
	}
	if readable && subtle.ConstantTimeCompare([]byte(phoneCodeHash(slot, phone, code)), []byte(stored)) == 1 {
		if err := store.refundTry(ctx, key, stored); err != nil {
			common.SysError(common.LogText("phone code store failed: %s", err.Error()))
		}
		return nil
	}
	if tries >= maxTries {
		if _, err := store.removeIf(ctx, key, stored); err != nil {
			common.SysError(common.LogText("phone code store failed: %s", err.Error()))
		}
		return ErrPhoneCodeTooManyTries
	}
	return ErrPhoneCodeIncorrect
}

// PhoneCodeLive reports whether slot holds a code for phone that can still be
// entered. It counts no try.
func PhoneCodeLive(ctx context.Context, slot string, phone string) bool {
	store, key := currentPhoneCodeStore(), phoneCodeKey(slot, phone)
	hash, _, live, err := store.takeTry(ctx, key, max(common.PhoneVerificationMaxAttempts, 1))
	if err == nil && live {
		err = store.refundTry(ctx, key, hash)
	}
	if err != nil {
		common.SysError(common.LogText("phone code store failed: %s", err.Error()))
	}
	return live
}

// ConsumePhoneCode uses up a code CheckPhoneCode accepted. It reports false
// when the code was used or replaced meanwhile.
func ConsumePhoneCode(ctx context.Context, slot string, phone string, raw string) bool {
	code, _ := ReadPhoneCode(raw)
	removed, err := currentPhoneCodeStore().removeIf(ctx, phoneCodeKey(slot, phone), phoneCodeHash(slot, phone, code))
	if err != nil {
		common.SysError(common.LogText("phone code store failed: %s", err.Error()))
	}
	return removed
}

func phoneCodeKey(slot string, phone string) string {
	return phoneCodeRedisPrefix + "code:" + slot + ":" + phone
}

// phoneCodeHash keeps codes out of the store; the key is the session secret
// every instance shares.
func phoneCodeHash(slot string, phone string, code string) string {
	return common.GenerateHMACWithKey([]byte("phone-code-v1:"+common.SessionSecret), slot+"\x00"+phone+"\x00"+code)
}

type phoneCodeRefusal int

const (
	phoneCodeReserved phoneCodeRefusal = iota
	phoneCodeWait
	phoneCodeOverNumber
	phoneCodeOverAddress
	phoneCodeOverDay
)

type phoneCodeReservation struct {
	wait, number, address, day             string
	waitFor                                time.Duration
	numberLimit, addressLimit, dayLimit    int
	numberWindow, addressWindow, dayWindow time.Duration
}

type phoneCodeStore interface {
	// reserve checks the wait and the limits and, when none refuses, starts the
	// wait and counts the send, in one atomic step.
	reserve(ctx context.Context, r phoneCodeReservation) (phoneCodeRefusal, time.Duration, error)
	// release drops a wait and takes one send back from each of counters, in
	// one atomic step. A counter at zero or gone is left as it is: no count
	// goes below zero, no key is made and no counter's remaining life changes.
	release(ctx context.Context, wait string, counters ...string) error
	put(ctx context.Context, key string, hash string, life time.Duration) error
	// takeTry counts a try on a live code and returns its hash and the tries.
	takeTry(ctx context.Context, key string, maxTries int) (hash string, tries int, live bool, err error)
	refundTry(ctx context.Context, key string, hash string) error
	// removeIf removes the code when it still has hash.
	removeIf(ctx context.Context, key string, hash string) (bool, error)
}

func currentPhoneCodeStore() phoneCodeStore {
	if common.RedisEnabled && common.RDB != nil {
		return redisPhoneCodeStore{client: common.RDB}
	}
	return memoryPhoneCodes
}

// The Redis store keeps the code as a hash {h: code hash, t: tries}.
type redisPhoneCodeStore struct {
	client *redis.Client
}

var redisPhoneCodeReserve = redis.NewScript(`
local wait = redis.call('PTTL', KEYS[1])
if wait > 0 then return {1, wait} end
local limits = {ARGV[2], ARGV[3], ARGV[4]}
for i = 1, 3 do
  local limit = tonumber(limits[i])
  if i < 3 or limit > 0 then
    if tonumber(redis.call('GET', KEYS[i + 1]) or '0') >= limit then
      return {i + 1, redis.call('PTTL', KEYS[i + 1])}
    end
  end
end
redis.call('SET', KEYS[1], '1', 'PX', ARGV[1])
for i = 1, 3 do
  if redis.call('INCR', KEYS[i + 1]) == 1 or redis.call('PTTL', KEYS[i + 1]) < 0 then
    redis.call('PEXPIRE', KEYS[i + 1], ARGV[i + 4])
  end
end
return {0, 0}
`)

var redisPhoneCodeRelease = redis.NewScript(`
redis.call('DEL', KEYS[1])
for i = 2, #KEYS do
  if tonumber(redis.call('GET', KEYS[i]) or '0') > 0 then
    redis.call('DECR', KEYS[i])
  end
end
return 1
`)

var redisPhoneCodePut = redis.NewScript(`
redis.call('DEL', KEYS[1])
redis.call('HSET', KEYS[1], 'h', ARGV[1], 't', 0)
redis.call('PEXPIRE', KEYS[1], ARGV[2])
return 1
`)

var redisPhoneCodeTakeTry = redis.NewScript(`
local h = redis.call('HGET', KEYS[1], 'h')
if not h then return {0, '', 0} end
local t = tonumber(redis.call('HGET', KEYS[1], 't') or '0')
if t >= tonumber(ARGV[1]) then
  redis.call('DEL', KEYS[1])
  return {0, '', 0}
end
t = redis.call('HINCRBY', KEYS[1], 't', 1)
return {1, h, t}
`)

var redisPhoneCodeRefundTry = redis.NewScript(`
if redis.call('HGET', KEYS[1], 'h') == ARGV[1] then
  redis.call('HINCRBY', KEYS[1], 't', -1)
end
return 1
`)

var redisPhoneCodeRemoveIf = redis.NewScript(`
if redis.call('HGET', KEYS[1], 'h') == ARGV[1] then
  return redis.call('DEL', KEYS[1])
end
return 0
`)

func (store redisPhoneCodeStore) reserve(ctx context.Context, r phoneCodeReservation) (phoneCodeRefusal, time.Duration, error) {
	values, err := redisPhoneCodeReserve.Run(ctx, store.client,
		[]string{r.wait, r.number, r.address, r.day},
		r.waitFor.Milliseconds(), r.numberLimit, r.addressLimit, r.dayLimit,
		r.numberWindow.Milliseconds(), r.addressWindow.Milliseconds(), r.dayWindow.Milliseconds(),
	).Int64Slice()
	if err != nil {
		return 0, 0, err
	}
	if len(values) != 2 {
		return 0, 0, fmt.Errorf("unexpected phone code reply length %d", len(values))
	}
	return phoneCodeRefusal(values[0]), time.Duration(max(values[1], 0)) * time.Millisecond, nil
}

func (store redisPhoneCodeStore) release(ctx context.Context, wait string, counters ...string) error {
	return redisPhoneCodeRelease.Run(ctx, store.client, append([]string{wait}, counters...)).Err()
}

func (store redisPhoneCodeStore) put(ctx context.Context, key string, hash string, life time.Duration) error {
	return redisPhoneCodePut.Run(ctx, store.client, []string{key}, hash, life.Milliseconds()).Err()
}

func (store redisPhoneCodeStore) takeTry(ctx context.Context, key string, maxTries int) (string, int, bool, error) {
	values, err := redisPhoneCodeTakeTry.Run(ctx, store.client, []string{key}, maxTries).Slice()
	if err != nil {
		return "", 0, false, err
	}
	if len(values) != 3 {
		return "", 0, false, fmt.Errorf("unexpected phone code reply length %d", len(values))
	}
	live, _ := values[0].(int64)
	hash, _ := values[1].(string)
	tries, _ := values[2].(int64)
	return hash, int(tries), live == 1 && hash != "", nil
}

func (store redisPhoneCodeStore) refundTry(ctx context.Context, key string, hash string) error {
	return redisPhoneCodeRefundTry.Run(ctx, store.client, []string{key}, hash).Err()
}

func (store redisPhoneCodeStore) removeIf(ctx context.Context, key string, hash string) (bool, error) {
	removed, err := redisPhoneCodeRemoveIf.Run(ctx, store.client, []string{key}, hash).Int64()
	if errors.Is(err, redis.Nil) {
		return false, nil
	}
	return removed == 1, err
}

// The memory store serves one instance without Redis.
type memoryPhoneCodeStore struct {
	mutex     sync.Mutex
	entries   map[string]*memoryPhoneCodeEntry
	lastSweep time.Time
}

type memoryPhoneCodeEntry struct {
	count   int
	hash    string
	tries   int
	expires time.Time
}

var memoryPhoneCodes = &memoryPhoneCodeStore{entries: map[string]*memoryPhoneCodeEntry{}}

// live returns the unexpired entry for key; the caller holds the mutex.
func (store *memoryPhoneCodeStore) live(key string, now time.Time) *memoryPhoneCodeEntry {
	entry, ok := store.entries[key]
	if !ok {
		return nil
	}
	if !now.Before(entry.expires) {
		delete(store.entries, key)
		return nil
	}
	return entry
}

func (store *memoryPhoneCodeStore) reserve(_ context.Context, r phoneCodeReservation) (phoneCodeRefusal, time.Duration, error) {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	now := phoneCodeClock()
	// Expired entries go at most once a minute, so a large store is not
	// scanned on every request.
	if len(store.entries) > phoneCodeMemorySweep && now.Sub(store.lastSweep) >= time.Minute {
		store.lastSweep = now
		for key := range store.entries {
			store.live(key, now)
		}
	}
	if wait := store.live(r.wait, now); wait != nil {
		return phoneCodeWait, wait.expires.Sub(now), nil
	}
	counters := []struct {
		key     string
		limit   int
		window  time.Duration
		refusal phoneCodeRefusal
	}{
		{r.number, r.numberLimit, r.numberWindow, phoneCodeOverNumber},
		{r.address, r.addressLimit, r.addressWindow, phoneCodeOverAddress},
		{r.day, r.dayLimit, r.dayWindow, phoneCodeOverDay},
	}
	for _, counter := range counters {
		if counter.refusal == phoneCodeOverDay && counter.limit <= 0 {
			continue
		}
		if entry := store.live(counter.key, now); entry != nil && entry.count >= counter.limit {
			return counter.refusal, entry.expires.Sub(now), nil
		}
	}
	store.entries[r.wait] = &memoryPhoneCodeEntry{expires: now.Add(r.waitFor)}
	for _, counter := range counters {
		if entry := store.live(counter.key, now); entry != nil {
			entry.count++
		} else {
			store.entries[counter.key] = &memoryPhoneCodeEntry{count: 1, expires: now.Add(counter.window)}
		}
	}
	return phoneCodeReserved, 0, nil
}

func (store *memoryPhoneCodeStore) release(_ context.Context, wait string, counters ...string) error {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	delete(store.entries, wait)
	now := phoneCodeClock()
	for _, key := range counters {
		if entry := store.live(key, now); entry != nil && entry.count > 0 {
			entry.count--
		}
	}
	return nil
}

func (store *memoryPhoneCodeStore) put(_ context.Context, key string, hash string, life time.Duration) error {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	store.entries[key] = &memoryPhoneCodeEntry{hash: hash, expires: phoneCodeClock().Add(life)}
	return nil
}

func (store *memoryPhoneCodeStore) takeTry(_ context.Context, key string, maxTries int) (string, int, bool, error) {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	entry := store.live(key, phoneCodeClock())
	if entry == nil || entry.hash == "" {
		return "", 0, false, nil
	}
	if entry.tries >= maxTries {
		delete(store.entries, key)
		return "", 0, false, nil
	}
	entry.tries++
	return entry.hash, entry.tries, true, nil
}

func (store *memoryPhoneCodeStore) refundTry(_ context.Context, key string, hash string) error {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	if entry := store.live(key, phoneCodeClock()); entry != nil && entry.hash == hash && entry.tries > 0 {
		entry.tries--
	}
	return nil
}

func (store *memoryPhoneCodeStore) removeIf(_ context.Context, key string, hash string) (bool, error) {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	if entry := store.live(key, phoneCodeClock()); entry != nil && entry.hash == hash {
		delete(store.entries, key)
		return true, nil
	}
	return false, nil
}

// phoneCodeClock is the clock of the memory store and of the daily counter.
var phoneCodeClock = time.Now

// ResetPhoneCodesForTest empties the memory store and sets its clock, nil for
// the real one.
func ResetPhoneCodesForTest(clock func() time.Time) {
	memoryPhoneCodes.mutex.Lock()
	defer memoryPhoneCodes.mutex.Unlock()
	memoryPhoneCodes.entries = map[string]*memoryPhoneCodeEntry{}
	memoryPhoneCodes.lastSweep = time.Time{}
	phoneCodeClock = time.Now
	if clock != nil {
		phoneCodeClock = clock
	}
}
