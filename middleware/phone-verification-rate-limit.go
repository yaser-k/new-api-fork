package middleware

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
)

const (
	PhoneVerificationRateLimitMark = "PV"
	PhoneVerificationMaxRequests   = 2  // at most 2 requests
	PhoneVerificationDuration      = 30 // in 30 seconds per client address
)

// PhoneVerificationEnabled answers a phone code route with "not enabled"
// while the phone verification switch is off, before any other check runs.
func PhoneVerificationEnabled() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !common.PhoneVerificationEnabled {
			common.ApiError(c, model.ErrPhoneVerificationDisabled)
			c.Abort()
			return
		}
		c.Next()
	}
}

// PhoneVerificationRateLimit holds the phone code routes to a few requests per
// client address, as EmailVerificationRateLimit holds the email code route, in
// a budget of their own. The per-number wait and the daily and hourly limits
// are counted where the code is made (model.ReservePhoneCode).
func PhoneVerificationRateLimit() gin.HandlerFunc {
	inMemoryRateLimiter.Init(common.RateLimitKeyExpirationDuration)
	return func(c *gin.Context) {
		if common.RedisEnabled {
			allowed, _, ttlSeconds, err := redisFixedWindowTake(
				c.Request.Context(),
				redisIPRateLimitKey(PhoneVerificationRateLimitMark, c.ClientIP()),
				PhoneVerificationMaxRequests,
				PhoneVerificationDuration,
			)
			if err == nil {
				if allowed {
					c.Next()
					return
				}
				waitSeconds := int64(PhoneVerificationDuration)
				if ttlSeconds > 0 {
					waitSeconds = ttlSeconds
				}
				common.ApiErrorStatus(c, http.StatusTooManyRequests, common.NewMessage("Please wait {{seconds}} seconds before requesting another verification code.", map[string]any{"seconds": waitSeconds}))
				c.Abort()
				return
			}
		}
		if !inMemoryRateLimiter.Request(PhoneVerificationRateLimitMark+":"+c.ClientIP(), PhoneVerificationMaxRequests, PhoneVerificationDuration) {
			common.ApiErrorStatus(c, http.StatusTooManyRequests, common.NewMessage("Please wait before requesting another verification code."))
			c.Abort()
			return
		}
		c.Next()
	}
}
