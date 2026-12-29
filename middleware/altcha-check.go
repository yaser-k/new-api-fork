package middleware

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/service/altcha"
	"github.com/gin-gonic/gin"
)

const (
	altchaAnswerHeader = "X-Altcha-Payload"

	// A puzzle costs the server a key derivation, so each client address gets
	// a number of them in a budget of their own. It is far above the critical
	// limit that register, sign-in and reset share for an address, so that it
	// never stops a sign-up those routes would still take.
	altchaPuzzleRateLimitMark = "AC"
	altchaPuzzleMaxRequests   = 300
	altchaPuzzleDuration      = 10 * 60
)

// AltchaCheck refuses a request without a fresh proof of work while the check
// for sign-up, code and password reset requests is on.
func AltchaCheck() gin.HandlerFunc {
	return func(c *gin.Context) {
		if altcha.CheckEnabled() && !PassAltcha(c) {
			c.Abort()
			return
		}
		c.Next()
	}
}

// PassAltcha checks the answer a request carries and uses it up. Without a
// good one it writes the refusal, the same for every reason; the log names
// the reason.
func PassAltcha(c *gin.Context) bool {
	result, solvingTime := altcha.Check(c.Request.Context(), c.GetHeader(altchaAnswerHeader))
	if result == altcha.ResultOK {
		common.SysLog(common.LogText("ALTCHA check: route=%s result=%s solved_ms=%d", c.FullPath(), result, solvingTime.Milliseconds()))
		return true
	}
	common.SysLog(common.LogText("ALTCHA check: route=%s result=%s", c.FullPath(), result))
	common.ApiErrorStatus(c, http.StatusOK,
		common.NewMessage("The automatic check against bots did not finish. Try again; if it happens again, reload the page."),
		gin.H{"message": i18n.T(c, i18n.MsgAltchaRequired), "code": "altcha_required"})
	return false
}

// AltchaPuzzleRateLimit holds the puzzle route to its budget. It counts in
// memory while Redis fails, so that sign-up stays open.
func AltchaPuzzleRateLimit() gin.HandlerFunc {
	inMemoryRateLimiter.Init(common.RateLimitKeyExpirationDuration)
	return func(c *gin.Context) {
		if common.RedisEnabled {
			allowed, _, ttlSeconds, err := redisFixedWindowTake(c.Request.Context(),
				redisIPRateLimitKey(altchaPuzzleRateLimitMark, c.ClientIP()), altchaPuzzleMaxRequests, altchaPuzzleDuration)
			if err == nil {
				if !allowed {
					writeRateLimited(c, ttlSeconds)
				}
				return
			}
		}
		memoryRateLimiter(c, altchaPuzzleMaxRequests, altchaPuzzleDuration, altchaPuzzleRateLimitMark)
	}
}
