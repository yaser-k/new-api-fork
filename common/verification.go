package common

import (
	"crypto/subtle"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

type verificationValue struct {
	code string
	time time.Time
	// wrong counts the wrong guesses at the code. claimed marks a code
	// ConsumeCodeWithKey took: it matches nothing until RestoreCodeWithKey
	// puts it back, and keeps its time and its count meanwhile.
	wrong   int
	claimed bool
}

const (
	EmailVerificationPurpose = "v"
	PasswordResetPurpose     = "r"
)

var verificationMutex sync.Mutex
var verificationMap map[string]verificationValue
var verificationMapMaxSize = 10
var VerificationValidMinutes = 10

// VerificationMaxWrongGuesses is the wrong guess that voids a mailed sign-up
// code. The password reset token is too long to guess and is not counted, so
// wrong tokens cannot void the link its owner holds.
const VerificationMaxWrongGuesses = 5

func GenerateVerificationCode(length int) string {
	code := uuid.New().String()
	code = strings.Replace(code, "-", "", -1)
	if length == 0 {
		return code
	}
	return code[:length]
}

func RegisterVerificationCodeWithKey(key string, code string, purpose string) {
	verificationMutex.Lock()
	defer verificationMutex.Unlock()
	verificationMap[purpose+key] = verificationValue{
		code: code,
		time: time.Now(),
	}
	if len(verificationMap) > verificationMapMaxSize {
		removeExpiredPairs()
	}
}

// IssueVerificationCodeWithKey returns the code to send for key. While the
// code kept for key can still be entered it is that code, with the time it
// has left, so a new request does not void a code its owner is using and does
// not extend it. Otherwise code is kept as RegisterVerificationCodeWithKey
// keeps it, and fresh is true.
func IssueVerificationCodeWithKey(key string, code string, purpose string) (issued string, validFor time.Duration, fresh bool) {
	verificationMutex.Lock()
	defer verificationMutex.Unlock()
	mapKey := purpose + key
	now := time.Now()
	life := time.Duration(VerificationValidMinutes) * time.Minute
	if value, okay := verificationMap[mapKey]; okay && !value.claimed && now.Sub(value.time) < life {
		return value.code, life - now.Sub(value.time), false
	}
	verificationMap[mapKey] = verificationValue{code: code, time: now}
	if len(verificationMap) > verificationMapMaxSize {
		removeExpiredPairs()
	}
	return code, life, true
}

func VerifyCodeWithKey(key string, code string, purpose string) bool {
	verificationMutex.Lock()
	defer verificationMutex.Unlock()
	return matchVerificationCode(key, code, purpose, false)
}

// ConsumeCodeWithKey atomically verifies and claims a single-use code so
// concurrent requests cannot replay the same token.
func ConsumeCodeWithKey(key string, code string, purpose string) bool {
	verificationMutex.Lock()
	defer verificationMutex.Unlock()
	return matchVerificationCode(key, code, purpose, true)
}

// matchVerificationCode compares code with the code kept for key and claims
// it when claim is set. A wrong guess at a sign-up code is counted, and the
// guess that reaches VerificationMaxWrongGuesses removes the code, which then
// answers as an invalid one. The caller holds verificationMutex.
func matchVerificationCode(key string, code string, purpose string, claim bool) bool {
	mapKey := purpose + key
	value, okay := verificationMap[mapKey]
	if !okay {
		return false
	}
	if int(time.Since(value.time).Seconds()) >= VerificationValidMinutes*60 {
		delete(verificationMap, mapKey)
		return false
	}
	if value.claimed {
		return false
	}
	if subtle.ConstantTimeCompare([]byte(code), []byte(value.code)) != 1 {
		if purpose != EmailVerificationPurpose {
			return false
		}
		value.wrong++
		if value.wrong >= VerificationMaxWrongGuesses {
			delete(verificationMap, mapKey)
			return false
		}
		verificationMap[mapKey] = value
		return false
	}
	if claim {
		value.claimed = true
		verificationMap[mapKey] = value
	}
	return true
}

// RestoreCodeWithKey puts back a code that ConsumeCodeWithKey took for an
// attempt that then failed, so the code stays usable for another try, with
// the expiry and the wrong guesses it had. A code issued for the key since
// then is kept instead.
func RestoreCodeWithKey(key string, code string, purpose string) {
	verificationMutex.Lock()
	defer verificationMutex.Unlock()
	mapKey := purpose + key
	value, okay := verificationMap[mapKey]
	if !okay || !value.claimed || subtle.ConstantTimeCompare([]byte(code), []byte(value.code)) != 1 {
		return
	}
	value.claimed = false
	verificationMap[mapKey] = value
}

// WithdrawCodeWithKey removes code when it is the one kept for key: a code
// that was not delivered. It counts no guess, and a code issued for the key
// since then is kept.
func WithdrawCodeWithKey(key string, code string, purpose string) {
	verificationMutex.Lock()
	defer verificationMutex.Unlock()
	mapKey := purpose + key
	if value, okay := verificationMap[mapKey]; okay && subtle.ConstantTimeCompare([]byte(code), []byte(value.code)) == 1 {
		delete(verificationMap, mapKey)
	}
}

func DeleteKey(key string, purpose string) {
	verificationMutex.Lock()
	defer verificationMutex.Unlock()
	delete(verificationMap, purpose+key)
}

// no lock inside, so the caller must lock the verificationMap before calling!
func removeExpiredPairs() {
	now := time.Now()
	for key := range verificationMap {
		if int(now.Sub(verificationMap[key].time).Seconds()) >= VerificationValidMinutes*60 {
			delete(verificationMap, key)
		}
	}
}

func init() {
	verificationMutex.Lock()
	defer verificationMutex.Unlock()
	verificationMap = make(map[string]verificationValue)
}
