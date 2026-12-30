package model

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"

	"github.com/go-redis/redis/v8"
)

// A mail a signed-out visitor asks for, the sign-up code or the password
// reset link, is limited per recipient address and purpose: a wait between
// two mails, and a count of mails in a day. One atomic step checks both,
// starts the wait and counts the mail; a mail that was not sent gives both
// back, so only sent mails count. The wait and the count live where the phone
// code keeps its own: in Redis when Redis is enabled, so all instances share
// them, and in this process otherwise.

const (
	// AccountMailResendWait is the wait between two mails of one purpose to
	// one address.
	AccountMailResendWait = 60 * time.Second
	// AccountMailDailyLimit is how many mails of one purpose one address gets
	// in the 24 hours after the first of them.
	AccountMailDailyLimit  = 10
	accountMailCountWindow = 24 * time.Hour
	accountMailRedisPrefix = "accountMail:v1:"
)

// AccountMailReservation is a mail ReserveAccountMail counted, for
// ReleaseAccountMail.
type AccountMailReservation struct {
	wait, count string
}

var redisAccountMailReserve = redis.NewScript(`
if redis.call('PTTL', KEYS[1]) > 0 then return 0 end
if tonumber(redis.call('GET', KEYS[2]) or '0') >= tonumber(ARGV[2]) then return 0 end
redis.call('SET', KEYS[1], '1', 'PX', ARGV[1])
if redis.call('INCR', KEYS[2]) == 1 or redis.call('PTTL', KEYS[2]) < 0 then
  redis.call('PEXPIRE', KEYS[2], ARGV[3])
end
return 1
`)

// ReserveAccountMail counts a mail of purpose to email, an address in the
// normal form, and starts the wait before the next one. It returns nil for a
// mail that must not be sent: the wait after the last mail has not passed,
// the address has had its mails of the day, or the store failed. Of requests
// at once for one address and purpose exactly one passes.
func ReserveAccountMail(ctx context.Context, purpose string, email string) *AccountMailReservation {
	reservation := &AccountMailReservation{
		wait:  accountMailRedisPrefix + "wait:" + purpose + ":" + email,
		count: accountMailRedisPrefix + "count:" + purpose + ":" + email,
	}
	reserved := false
	if common.RedisEnabled && common.RDB != nil {
		var err error
		reserved, err = redisAccountMailReserve.Run(ctx, common.RDB, []string{reservation.wait, reservation.count},
			AccountMailResendWait.Milliseconds(), AccountMailDailyLimit, accountMailCountWindow.Milliseconds()).Bool()
		if err != nil {
			common.SysError(common.LogText("account mail limit store failed: %s", err.Error()))
			return nil
		}
	} else {
		reserved = memoryPhoneCodes.reserveAccountMail(reservation)
	}
	if !reserved {
		return nil
	}
	return reservation
}

// ReleaseAccountMail gives back the wait and the count of a mail that was not
// sent, in one step of the store, so the next request for the address may
// send at once. A store failure is logged and changes nothing for the caller.
func ReleaseAccountMail(ctx context.Context, reservation *AccountMailReservation) {
	if err := currentPhoneCodeStore().release(ctx, reservation.wait, reservation.count); err != nil {
		common.SysError(common.LogText("account mail limit store failed: %s", err.Error()))
	}
}

func (store *memoryPhoneCodeStore) reserveAccountMail(r *AccountMailReservation) bool {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	now := phoneCodeClock()
	// As in reserve: expired entries go at most once a minute.
	if len(store.entries) > phoneCodeMemorySweep && now.Sub(store.lastSweep) >= time.Minute {
		store.lastSweep = now
		for key := range store.entries {
			store.live(key, now)
		}
	}
	if store.live(r.wait, now) != nil {
		return false
	}
	count := store.live(r.count, now)
	if count != nil && count.count >= AccountMailDailyLimit {
		return false
	}
	store.entries[r.wait] = &memoryPhoneCodeEntry{expires: now.Add(AccountMailResendWait)}
	if count != nil {
		count.count++
	} else {
		store.entries[r.count] = &memoryPhoneCodeEntry{count: 1, expires: now.Add(accountMailCountWindow)}
	}
	return true
}
