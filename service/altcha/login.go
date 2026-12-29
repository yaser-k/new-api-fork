package altcha

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
)

const (
	loginFailureWindow = 15 * time.Minute
	// loginFailuresKept is the largest AltchaLoginFailures: older failures of
	// a key never decide anything.
	loginFailuresKept = 100

	loginNameKeyPrefix    = "altcha:login:name:"
	loginAddressKeyPrefix = "altcha:login:addr:"
)

// loginFailures holds the times of the failed tries of a key, newest first.
var loginFailures memoryStore[[]int64]

// The keys hold a keyed hash: neither the name typed nor the address can be
// read back from the store.
func loginNameKey(name string) string {
	return loginNameKeyPrefix + common.GenerateHMAC("altcha login name:"+strings.ToLower(strings.TrimSpace(name)))
}

func loginAddressKey(address string) string {
	return loginAddressKeyPrefix + common.GenerateHMAC("altcha login address:"+address)
}

// LoginNeedsAnswer reports whether a sign-in has to carry an answer: enough
// tries failed for the name typed or from the address in the last 15 minutes.
// It says the same for a name no account has. When the failures cannot be
// read no answer is asked for.
func LoginNeedsAnswer(ctx context.Context, name, address string) bool {
	return loginNeedsAnswer(ctx, name, address, false)
}

// LoginFailed counts a try with a wrong name or password and reports whether
// the next one has to carry an answer.
func LoginFailed(ctx context.Context, name, address string) bool {
	return loginNeedsAnswer(ctx, name, address, true)
}

func loginNeedsAnswer(ctx context.Context, name, address string, failed bool) bool {
	current := currentSettings()
	if !current.loginCheck {
		return false
	}
	if current.loginFailures == 0 {
		return true
	}
	now := time.Now()
	keys := []string{loginNameKey(name), loginAddressKey(address)}
	deciding, err := decidingFailures(ctx, keys, int64(current.loginFailures-1), now, failed)
	if err != nil {
		common.SysError(common.LogText("ALTCHA sign-in failures could not be read, no answer is asked for: %v", err))
		return false
	}
	// The try that reaches the number of failures is still inside the window.
	oldest := now.Add(-loginFailureWindow).Unix()
	return slices.ContainsFunc(deciding, func(at int64) bool { return at > oldest })
}

// decidingFailures returns, for each key that has one, the time of the
// failure at index from the newest. With failed, a failure is added first.
func decidingFailures(ctx context.Context, keys []string, index int64, now time.Time, failed bool) ([]int64, error) {
	var times []int64
	if !common.RedisEnabled {
		loginFailures.Lock()
		defer loginFailures.Unlock()
		for _, key := range keys {
			failures, _ := loginFailures.get(key)
			if failed {
				failures = append([]int64{now.Unix()}, failures[:min(len(failures), loginFailuresKept-1)]...)
				loginFailures.put(key, failures, now.Add(loginFailureWindow))
			}
			if index < int64(len(failures)) {
				times = append(times, failures[index])
			}
		}
		return times, nil
	}
	if common.RDB == nil {
		return nil, errRedisUnavailable
	}
	ctx, cancel := redisContext(ctx)
	defer cancel()
	pipeline := common.RDB.TxPipeline()
	deciding := make([]*redis.StringCmd, len(keys))
	for i, key := range keys {
		if failed {
			pipeline.LPush(ctx, key, now.Unix())
			pipeline.LTrim(ctx, key, 0, loginFailuresKept-1)
			pipeline.Expire(ctx, key, loginFailureWindow)
		}
		deciding[i] = pipeline.LIndex(ctx, key, index)
	}
	if _, err := pipeline.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return nil, err
	}
	for _, command := range deciding {
		value, err := command.Result()
		if errors.Is(err, redis.Nil) {
			continue
		}
		if err != nil {
			return nil, err
		}
		at, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return nil, err
		}
		times = append(times, at)
	}
	return times, nil
}

// LoginSucceeded forgets the failed tries of a name after its right password.
// Those of the address stay: whoever knows one password could otherwise try
// any number of others.
func LoginSucceeded(ctx context.Context, name string) {
	if !currentSettings().loginCheck {
		return
	}
	key := loginNameKey(name)
	if !common.RedisEnabled {
		loginFailures.Lock()
		defer loginFailures.Unlock()
		loginFailures.remove(key)
		return
	}
	err := errRedisUnavailable
	if common.RDB != nil {
		ctx, cancel := redisContext(ctx)
		defer cancel()
		err = common.RDB.Del(ctx, key).Err()
	}
	if err != nil {
		common.SysError(common.LogText("ALTCHA sign-in failures of a name could not be cleared: %v", err))
	}
}
