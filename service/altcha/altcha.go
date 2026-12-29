// Package altcha is a proof-of-work check for public account routes: the
// server signs a puzzle, the browser computes its answer, and the server
// checks the answer without another party.
package altcha

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"math"
	"math/big"
	"time"

	"github.com/QuantumNous/new-api/common"
	altchalib "github.com/altcha-org/altcha-lib-go/v2"
)

const (
	algorithm = "PBKDF2/SHA-256"
	cost      = 5000
	keyLength = 32

	puzzleLifetime  = 10 * time.Minute
	maxAnswerLength = 4096
	maxSolvingTime  = 10 * time.Minute
)

// Result is what a checked answer turned out to be, as the log names it.
type Result string

const (
	ResultOK        Result = "ok"
	ResultMissing   Result = "missing"
	ResultMalformed Result = "malformed"
	ResultSignature Result = "signature"
	ResultExpired   Result = "expired"
	ResultUsed      Result = "used"
)

// settings is one consistent copy of the saved options.
type settings struct {
	check, loginCheck                   bool
	loginFailures, loginAddressFailures int
	maxCounter                          int
}

func currentSettings() settings {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return settings{
		check: common.AltchaCheckEnabled, loginCheck: common.AltchaLoginCheckEnabled,
		loginFailures: common.AltchaLoginFailures, loginAddressFailures: common.AltchaLoginAddressFailures,
		maxCounter: common.AltchaMaxCounter,
	}
}

// CheckEnabled reports whether sign-up, code and reset requests are checked.
func CheckEnabled() bool {
	return currentSettings().check
}

// PuzzlesEnabled reports whether any route may ask for an answer.
func PuzzlesEnabled() bool {
	current := currentSettings()
	return current.check || current.loginCheck
}

// secret derives a key of this package from the server's secret, so nothing
// new has to be stored and every node of a cluster has the same one.
func secret(label string) string {
	mac := hmac.New(sha512.New, []byte(common.CryptoSecret))
	mac.Write([]byte(label))
	return hex.EncodeToString(mac.Sum(nil))
}

func signatureSecret() string    { return secret("altcha challenge signature") }
func keySignatureSecret() string { return secret("altcha key signature") }

// NewPuzzle signs a puzzle. The server picks its answer, between half of the
// configured maximum and all of it, so that solving one takes about as long
// as any other and checking one needs no key derivation.
func NewPuzzle() (altchalib.Challenge, error) {
	highest := currentSettings().maxCounter
	lowest := (highest + 1) / 2
	offset, err := rand.Int(rand.Reader, big.NewInt(int64(highest-lowest+1)))
	if err != nil {
		return altchalib.Challenge{}, err
	}
	counter, expiresAt := lowest+int(offset.Int64()), time.Now().Add(puzzleLifetime)
	return altchalib.CreateChallenge(altchalib.CreateChallengeOptions{
		Algorithm: algorithm, Cost: cost, KeyLength: keyLength,
		Counter: &counter, ExpiresAt: &expiresAt, DeriveKey: altchalib.DeriveKeyPBKDF2(),
		HMACAlgorithm:       altchalib.SHA512,
		HMACSignatureSecret: signatureSecret(), HMACKeySignatureSecret: keySignatureSecret(),
	})
}

// Check reads the answer a request carries and uses it up. For an accepted
// answer it also returns the solving time the browser reported.
func Check(ctx context.Context, answer string) (Result, time.Duration) {
	if answer == "" {
		return ResultMissing, 0
	}
	if len(answer) > maxAnswerLength {
		return ResultMalformed, 0
	}
	decoded, err := base64.StdEncoding.DecodeString(answer)
	if err != nil {
		return ResultMalformed, 0
	}
	var payload altchalib.Payload
	if common.Unmarshal(decoded, &payload) != nil {
		return ResultMalformed, 0
	}
	// What the browser names here would decide the price of a key derivation.
	parameters := payload.Challenge.Parameters
	if parameters.Algorithm != algorithm || parameters.Cost != cost || parameters.KeyLength != keyLength || payload.Solution.Counter < 0 {
		return ResultMalformed, 0
	}
	// Both secrets are given and no DeriveKey, so the library compares two
	// signatures and can derive nothing. It takes the key as the proof and
	// does not look at the counter.
	verified, err := altchalib.VerifySolution(altchalib.VerifySolutionOptions{
		Challenge: payload.Challenge, Solution: payload.Solution, HMACAlgorithm: altchalib.SHA512,
		HMACSignatureSecret: signatureSecret(), HMACKeySignatureSecret: keySignatureSecret(),
	})
	switch {
	case err != nil:
		return ResultMalformed, 0
	case verified.Expired:
		return ResultExpired, 0
	case !verified.Verified:
		return ResultSignature, 0
	}
	// The signature is the same however the rest of the answer is rewritten.
	used := sha256.Sum256([]byte(payload.Challenge.Signature))
	if !firstUse(ctx, hex.EncodeToString(used[:]), time.Unix(parameters.ExpiresAt, 0)) {
		return ResultUsed, 0
	}
	milliseconds := min(max(math.Round(payload.Solution.Time), 0), float64(maxSolvingTime.Milliseconds()))
	return ResultOK, time.Duration(milliseconds) * time.Millisecond
}
