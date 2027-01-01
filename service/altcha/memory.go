package altcha

import (
	"container/list"
	"context"
	"errors"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
)

const (
	redisTimeout = 2 * time.Second
	// memoryLimit bounds each store of a server without Redis; the entry that
	// was written longest ago makes room for a new one.
	memoryLimit = 1 << 15
	// usedMargin keeps a used answer a little longer than the puzzle lives,
	// for servers whose clocks differ.
	usedMargin = time.Minute

	usedKeyPrefix = "altcha:used:"
)

var errRedisUnavailable = errors.New("Redis client is not initialized")

type memoryEntry[V any] struct {
	key       string
	value     V
	expiresAt time.Time
}

// memoryStore holds values until their time, for a server without Redis. The
// caller locks it.
type memoryStore[V any] struct {
	sync.Mutex
	entries map[string]*list.Element
	order   list.List // newest first
}

func (s *memoryStore[V]) get(key string) (value V, found bool) {
	element, found := s.entries[key]
	if !found {
		return value, false
	}
	entry := element.Value.(*memoryEntry[V])
	if !time.Now().Before(entry.expiresAt) {
		s.remove(key)
		return value, false
	}
	return entry.value, true
}

func (s *memoryStore[V]) put(key string, value V, expiresAt time.Time) {
	s.remove(key)
	if s.entries == nil {
		s.entries = make(map[string]*list.Element)
	}
	s.entries[key] = s.order.PushFront(&memoryEntry[V]{key: key, value: value, expiresAt: expiresAt})
	for len(s.entries) > memoryLimit {
		s.remove(s.order.Back().Value.(*memoryEntry[V]).key)
	}
}

func (s *memoryStore[V]) remove(key string) {
	if element, found := s.entries[key]; found {
		s.order.Remove(element)
		delete(s.entries, key)
	}
}

var usedAnswers memoryStore[struct{}]

// redisContext outlives the request: a client that hangs up must not make a
// Redis call fail and pass for a server without Redis.
func redisContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), redisTimeout)
}

// firstUse marks an answer as used until its puzzle has expired and reports
// whether it was unused. While Redis fails every answer counts as unused: a
// fault of ours never closes the sign-up.
func firstUse(ctx context.Context, answer string, expiresAt time.Time) bool {
	expiresAt = expiresAt.Add(usedMargin)
	if common.RedisEnabled {
		first, err := false, errRedisUnavailable
		if common.RDB != nil {
			ctx, cancel := redisContext(ctx)
			defer cancel()
			first, err = common.RDB.SetNX(ctx, usedKeyPrefix+answer, 1, time.Until(expiresAt)).Result()
		}
		if err != nil {
			common.SysError(common.LogText("ALTCHA answer accepted but could not be remembered: %v", err))
			return true
		}
		return first
	}
	usedAnswers.Lock()
	defer usedAnswers.Unlock()
	if _, used := usedAnswers.get(answer); used {
		return false
	}
	usedAnswers.put(answer, struct{}{}, expiresAt)
	return true
}
