package model

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// phoneCodeTestStore runs a test on one of the code stores, the memory store
// or Redis (miniredis), with a clock the test moves: the memory store and the
// day key read it, and miniredis is moved with it.
type phoneCodeTestStore struct {
	mu    sync.Mutex
	now   time.Time
	redis *miniredis.Miniredis
}

func usePhoneCodeTestStore(t *testing.T, store string, start time.Time) *phoneCodeTestStore {
	t.Helper()
	test := &phoneCodeTestStore{now: start}
	ResetPhoneCodesForTest(test.read)
	t.Cleanup(func() { ResetPhoneCodesForTest(nil) })
	if store == "redis" {
		test.redis = miniredis.RunT(t)
		client := redis.NewClient(&redis.Options{Addr: test.redis.Addr()})
		previousEnabled, previousClient := common.RedisEnabled, common.RDB
		common.RedisEnabled, common.RDB = true, client
		t.Cleanup(func() {
			_ = client.Close()
			common.RedisEnabled, common.RDB = previousEnabled, previousClient
		})
	}
	previous := [4]int{common.PhoneVerificationResendSeconds, common.PhoneVerificationNumberDailyLimit, common.PhoneVerificationAddressHourlyLimit, common.PhoneVerificationDailyLimit}
	common.PhoneVerificationResendSeconds, common.PhoneVerificationNumberDailyLimit = 60, 10
	common.PhoneVerificationAddressHourlyLimit, common.PhoneVerificationDailyLimit = 10, 0
	t.Cleanup(func() {
		common.PhoneVerificationResendSeconds, common.PhoneVerificationNumberDailyLimit = previous[0], previous[1]
		common.PhoneVerificationAddressHourlyLimit, common.PhoneVerificationDailyLimit = previous[2], previous[3]
	})
	return test
}

func (test *phoneCodeTestStore) read() time.Time {
	test.mu.Lock()
	defer test.mu.Unlock()
	return test.now
}

func (test *phoneCodeTestStore) advance(duration time.Duration) {
	test.mu.Lock()
	test.now = test.now.Add(duration)
	test.mu.Unlock()
	if test.redis != nil {
		test.redis.FastForward(duration)
	}
}

// phoneCodeCounter is a counter's count and the time it has left; a counter
// that is not there reads zero for both and present false.
type phoneCodeCounter struct {
	count   int
	life    time.Duration
	present bool
}

func (test *phoneCodeTestStore) counter(t *testing.T, key string) phoneCodeCounter {
	t.Helper()
	if test.redis != nil {
		if !test.redis.Exists(key) {
			return phoneCodeCounter{}
		}
		value, err := test.redis.Get(key)
		require.NoError(t, err)
		count, err := strconv.Atoi(value)
		require.NoError(t, err)
		return phoneCodeCounter{count: count, life: test.redis.TTL(key), present: true}
	}
	memoryPhoneCodes.mutex.Lock()
	defer memoryPhoneCodes.mutex.Unlock()
	entry := memoryPhoneCodes.live(key, test.read())
	if entry == nil {
		return phoneCodeCounter{}
	}
	return phoneCodeCounter{count: entry.count, life: entry.expires.Sub(test.read()), present: true}
}

// counters reads the number's, the client address's and the day's counter of
// a reservation, in that order.
func (test *phoneCodeTestStore) counters(t *testing.T, reservation *PhoneCodeReservation) [3]phoneCodeCounter {
	t.Helper()
	keys := reservation.keys
	return [3]phoneCodeCounter{test.counter(t, keys.number), test.counter(t, keys.address), test.counter(t, keys.day)}
}

func phoneCodeCounts(counters [3]phoneCodeCounter) [3]int {
	return [3]int{counters[0].count, counters[1].count, counters[2].count}
}

func reservePhoneCodeForTest(t *testing.T, phone string, address string) *PhoneCodeReservation {
	t.Helper()
	reservation, err := ReservePhoneCode(context.Background(), phone, address)
	require.NoError(t, err)
	require.NotNil(t, reservation)
	return reservation
}

var phoneCodeTestStores = []string{"memory", "redis"}

func TestPhoneCodeFailedSendsGiveBackEveryCount(t *testing.T) {
	for _, store := range phoneCodeTestStores {
		t.Run(store, func(t *testing.T) {
			test := usePhoneCodeTestStore(t, store, time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC))
			for range 3 {
				ReleasePhoneCode(context.Background(), reservePhoneCodeForTest(t, "+447911500001", "198.51.100.7"), false)
			}
			sent := reservePhoneCodeForTest(t, "+447911500001", "198.51.100.7")

			assert.Equal(t, [3]int{1, 1, 1}, phoneCodeCounts(test.counters(t, sent)), "number, address, day")
		})
	}
}

func TestPhoneCodeFailedSendBetweenTwoSentKeepsTheirCountsAndLives(t *testing.T) {
	for _, store := range phoneCodeTestStores {
		t.Run(store, func(t *testing.T) {
			test := usePhoneCodeTestStore(t, store, time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC))
			first := reservePhoneCodeForTest(t, "+447911500002", "2001:db8:5:1::10")
			started := test.counters(t, first)

			test.advance(61 * time.Second)
			failed := reservePhoneCodeForTest(t, "+447911500002", "2001:db8:5:1::20")
			before := test.counters(t, failed)
			ReleasePhoneCode(context.Background(), failed, false)
			after := test.counters(t, failed)
			for index := range after {
				assert.Equal(t, before[index].life, after[index].life, "a give-back keeps counter %d's life", index)
			}
			second := reservePhoneCodeForTest(t, "+447911500002", "2001:db8:5:1::30")

			ended := test.counters(t, second)
			assert.Equal(t, [3]int{2, 2, 2}, phoneCodeCounts(ended), "number, address, day")
			for index := range ended {
				assert.Equal(t, started[index].life-61*time.Second, ended[index].life, "counter %d keeps the life the first send started", index)
			}
		})
	}
}

func TestPhoneCodeReleaseAfterMidnightGivesBackTheReservationsDay(t *testing.T) {
	for _, store := range phoneCodeTestStores {
		t.Run(store, func(t *testing.T) {
			test := usePhoneCodeTestStore(t, store, time.Date(2026, 3, 4, 23, 59, 30, 0, time.UTC))
			failed := reservePhoneCodeForTest(t, "+447911500003", "198.51.100.8")
			test.advance(time.Minute)
			nextDay := reservePhoneCodeForTest(t, "+447911500004", "198.51.100.9")
			require.NotEqual(t, failed.keys.day, nextDay.keys.day)

			ReleasePhoneCode(context.Background(), failed, false)

			assert.Equal(t, [3]int{0, 0, 0}, phoneCodeCounts(test.counters(t, failed)), "the reservation's own number, address and day")
			assert.Equal(t, 1, test.counter(t, nextDay.keys.day).count, "the new day keeps its count")
		})
	}
}

func TestPhoneCodeSentButNotKeptKeepsEveryCount(t *testing.T) {
	for _, store := range phoneCodeTestStores {
		t.Run(store, func(t *testing.T) {
			test := usePhoneCodeTestStore(t, store, time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC))
			sent := reservePhoneCodeForTest(t, "+447911500005", "198.51.100.10")

			ReleasePhoneCode(context.Background(), sent, true)

			assert.Equal(t, [3]int{1, 1, 1}, phoneCodeCounts(test.counters(t, sent)), "number, address, day")
			again := reservePhoneCodeForTest(t, "+447911500005", "198.51.100.10")
			assert.Equal(t, [3]int{2, 2, 2}, phoneCodeCounts(test.counters(t, again)), "the wait is dropped, the counts stay")
		})
	}
}

func TestPhoneCodeGiveBackMakesNoCounterAndGoesNoLowerThanZero(t *testing.T) {
	for _, store := range phoneCodeTestStores {
		t.Run(store, func(t *testing.T) {
			test := usePhoneCodeTestStore(t, store, time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC))
			failed := reservePhoneCodeForTest(t, "+447911500006", "198.51.100.11")
			// The address counter lives an hour; the number's and the day's live on.
			test.advance(61 * time.Minute)

			ReleasePhoneCode(context.Background(), failed, false)
			ReleasePhoneCode(context.Background(), failed, false)

			counters := test.counters(t, failed)
			assert.Equal(t, [3]int{0, 0, 0}, phoneCodeCounts(counters), "number, address, day")
			assert.False(t, counters[1].present, "the expired address counter is not made again")
		})
	}
}
