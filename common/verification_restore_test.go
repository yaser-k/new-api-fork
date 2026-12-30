package common

import (
	"testing"

	"github.com/stretchr/testify/assert"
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
