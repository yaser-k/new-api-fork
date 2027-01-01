package common

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRestoreCodeWithKeyReturnsAClaimedCode(t *testing.T) {
	key := "restore@example.com"
	RegisterVerificationCodeWithKey(key, "111111", EmailVerificationPurpose)
	assert.True(t, ConsumeCodeWithKey(key, "111111", EmailVerificationPurpose))
	assert.False(t, VerifyCodeWithKey(key, "111111", EmailVerificationPurpose))

	RestoreCodeWithKey(key, "111111", EmailVerificationPurpose)
	assert.True(t, ConsumeCodeWithKey(key, "111111", EmailVerificationPurpose), "the restored code is usable once more")
	assert.False(t, ConsumeCodeWithKey(key, "111111", EmailVerificationPurpose), "and only once")
}

func TestRestoreCodeWithKeyKeepsANewerCode(t *testing.T) {
	key := "newer@example.com"
	RegisterVerificationCodeWithKey(key, "111111", EmailVerificationPurpose)
	assert.True(t, ConsumeCodeWithKey(key, "111111", EmailVerificationPurpose))
	RegisterVerificationCodeWithKey(key, "222222", EmailVerificationPurpose)

	RestoreCodeWithKey(key, "111111", EmailVerificationPurpose)
	assert.False(t, VerifyCodeWithKey(key, "111111", EmailVerificationPurpose))
	assert.True(t, VerifyCodeWithKey(key, "222222", EmailVerificationPurpose))
}

// ageVerificationCode moves the time the code for key was issued into the past.
func ageVerificationCode(t *testing.T, key string, purpose string, age time.Duration) {
	t.Helper()
	verificationMutex.Lock()
	defer verificationMutex.Unlock()
	value, ok := verificationMap[purpose+key]
	require.True(t, ok)
	value.time = value.time.Add(-age)
	verificationMap[purpose+key] = value
}

func TestRestoreCodeWithKeyKeepsTheFirstExpiryAndTheWrongGuesses(t *testing.T) {
	const key, code = "restore-expiry@example.com", "a1b2c3"
	t.Cleanup(func() { DeleteKey(key, EmailVerificationPurpose) })
	RegisterVerificationCodeWithKey(key, code, EmailVerificationPurpose)
	for range VerificationMaxWrongGuesses - 1 {
		require.False(t, VerifyCodeWithKey(key, "000000", EmailVerificationPurpose))
	}
	// The code is one minute from its end when an attempt claims it and fails.
	ageVerificationCode(t, key, EmailVerificationPurpose, time.Duration(VerificationValidMinutes-1)*time.Minute)
	require.True(t, ConsumeCodeWithKey(key, code, EmailVerificationPurpose))
	RestoreCodeWithKey(key, code, EmailVerificationPurpose)
	require.True(t, VerifyCodeWithKey(key, code, EmailVerificationPurpose), "the restored code is usable until its first expiry")

	ageVerificationCode(t, key, EmailVerificationPurpose, time.Minute)
	assert.False(t, VerifyCodeWithKey(key, code, EmailVerificationPurpose), "the restore gave it no new lifetime")

	RegisterVerificationCodeWithKey(key, code, EmailVerificationPurpose)
	for range VerificationMaxWrongGuesses - 1 {
		require.False(t, VerifyCodeWithKey(key, "000000", EmailVerificationPurpose))
	}
	require.True(t, ConsumeCodeWithKey(key, code, EmailVerificationPurpose))
	RestoreCodeWithKey(key, code, EmailVerificationPurpose)
	assert.False(t, VerifyCodeWithKey(key, "000000", EmailVerificationPurpose))
	assert.False(t, VerifyCodeWithKey(key, code, EmailVerificationPurpose), "the restore kept the wrong guesses made before it")
}

func TestSignUpCodeIsVoidAtTheFifthWrongGuess(t *testing.T) {
	const key, code = "guesses@example.com", "a1b2c3"
	t.Cleanup(func() { DeleteKey(key, EmailVerificationPurpose) })
	require.Equal(t, 5, VerificationMaxWrongGuesses)
	guess := func(wrong string, consume bool) bool {
		if consume {
			return ConsumeCodeWithKey(key, wrong, EmailVerificationPurpose)
		}
		return VerifyCodeWithKey(key, wrong, EmailVerificationPurpose)
	}

	RegisterVerificationCodeWithKey(key, code, EmailVerificationPurpose)
	for i := range 4 {
		require.False(t, guess("000000", i%2 == 1))
	}
	assert.True(t, VerifyCodeWithKey(key, code, EmailVerificationPurpose), "four wrong guesses leave the code")
	assert.True(t, VerifyCodeWithKey(key, code, EmailVerificationPurpose), "a right guess is not counted")

	require.False(t, guess("ffffff", false))
	assert.False(t, VerifyCodeWithKey(key, code, EmailVerificationPurpose), "the fifth wrong guess voids it")
	assert.False(t, ConsumeCodeWithKey(key, code, EmailVerificationPurpose))

	// A new code starts with no guesses against it.
	RegisterVerificationCodeWithKey(key, "d4e5f6", EmailVerificationPurpose)
	for range 4 {
		require.False(t, guess("000000", true))
	}
	assert.True(t, ConsumeCodeWithKey(key, "d4e5f6", EmailVerificationPurpose))
}

// The password reset token is too long to guess, so wrong tokens are not
// counted and cannot void the link its owner holds.
func TestPasswordResetTokenIsNotVoidedByWrongTokens(t *testing.T) {
	const key = "reset-guesses@example.com"
	t.Cleanup(func() { DeleteKey(key, PasswordResetPurpose) })
	token := GenerateVerificationCode(0)
	RegisterVerificationCodeWithKey(key, token, PasswordResetPurpose)
	for range 3 * VerificationMaxWrongGuesses {
		require.False(t, ConsumeCodeWithKey(key, GenerateVerificationCode(0), PasswordResetPurpose))
	}
	assert.True(t, ConsumeCodeWithKey(key, token, PasswordResetPurpose))
	assert.False(t, ConsumeCodeWithKey(key, token, PasswordResetPurpose), "and it is used once")
}

// A new request for a code that can still be entered gets that code and the
// time it has left; a code that is claimed, expired or gone is replaced.
func TestIssueVerificationCodeKeepsALiveCodeAndItsExpiry(t *testing.T) {
	const key = "issue@example.com"
	t.Cleanup(func() { DeleteKey(key, EmailVerificationPurpose) })
	life := time.Duration(VerificationValidMinutes) * time.Minute

	code, validFor, fresh := IssueVerificationCodeWithKey(key, "111111", EmailVerificationPurpose)
	assert.Equal(t, "111111", code)
	assert.Equal(t, life, validFor)
	assert.True(t, fresh)

	ageVerificationCode(t, key, EmailVerificationPurpose, 4*time.Minute)
	code, validFor, fresh = IssueVerificationCodeWithKey(key, "222222", EmailVerificationPurpose)
	assert.Equal(t, "111111", code, "the code its owner may be using stays")
	assert.InDelta(t, float64(life-4*time.Minute), float64(validFor), float64(time.Second), "and keeps its first expiry")
	assert.False(t, fresh)
	assert.False(t, VerifyCodeWithKey(key, "222222", EmailVerificationPurpose))

	// Withdrawing another code leaves it; withdrawing it removes it.
	WithdrawCodeWithKey(key, "222222", EmailVerificationPurpose)
	assert.True(t, VerifyCodeWithKey(key, "111111", EmailVerificationPurpose))

	// A claimed code is in use by an attempt, so the next request gets a new
	// one, which the attempt's restore does not replace.
	require.True(t, ConsumeCodeWithKey(key, "111111", EmailVerificationPurpose))
	code, _, fresh = IssueVerificationCodeWithKey(key, "333333", EmailVerificationPurpose)
	assert.Equal(t, "333333", code)
	assert.True(t, fresh)
	RestoreCodeWithKey(key, "111111", EmailVerificationPurpose)
	assert.True(t, VerifyCodeWithKey(key, "333333", EmailVerificationPurpose))

	ageVerificationCode(t, key, EmailVerificationPurpose, life)
	code, validFor, fresh = IssueVerificationCodeWithKey(key, "444444", EmailVerificationPurpose)
	assert.Equal(t, "444444", code, "an expired code is replaced")
	assert.Equal(t, life, validFor)
	assert.True(t, fresh)

	WithdrawCodeWithKey(key, "444444", EmailVerificationPurpose)
	assert.False(t, VerifyCodeWithKey(key, "444444", EmailVerificationPurpose))
}
