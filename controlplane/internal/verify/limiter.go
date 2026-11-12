package verify

import (
	"container/list"
	"net/netip"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// sourceLimiter rate-limits /verify decisions per client address (the
// derper's Source field; security review 6.4, H2). One flooding client
// cannot use up the fan-out for everyone else.
//
// It is bounded: at most maxSources addresses keep their own bucket, the
// least recently seen is dropped when a new one arrives. Requests without a
// valid Source all share one bucket, so omitting it gains nothing.
type sourceLimiter struct {
	limit      rate.Limit
	burst      int
	maxSources int

	mu      sync.Mutex
	order   *list.List // front = most recently used; values are string keys
	entries map[string]*list.Element
	buckets map[string]*rate.Limiter
}

// invalidSourceKey is the shared bucket for requests without a Source.
const invalidSourceKey = "invalid"

// DefaultMaxSources bounds the per-Source limiter table.
const DefaultMaxSources = 10000

func newSourceLimiter(perSecond float64, burst, maxSources int) *sourceLimiter {
	return &sourceLimiter{
		limit:      rate.Limit(perSecond),
		burst:      burst,
		maxSources: maxSources,
		order:      list.New(),
		entries:    make(map[string]*list.Element),
		buckets:    make(map[string]*rate.Limiter),
	}
}

// allow reports whether one more decision for source is within its rate at
// time now.
func (l *sourceLimiter) allow(source netip.Addr, now time.Time) bool {
	key := invalidSourceKey
	if source.IsValid() {
		key = source.Unmap().String()
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if el, ok := l.entries[key]; ok {
		l.order.MoveToFront(el)

		return l.buckets[key].AllowN(now, 1)
	}

	if l.order.Len() >= l.maxSources {
		oldest := l.order.Back()
		oldKey, _ := oldest.Value.(string)
		l.order.Remove(oldest)
		delete(l.entries, oldKey)
		delete(l.buckets, oldKey)
	}

	bucket := rate.NewLimiter(l.limit, l.burst)
	l.entries[key] = l.order.PushFront(key)
	l.buckets[key] = bucket

	return bucket.AllowN(now, 1)
}

// len is the number of tracked sources.
func (l *sourceLimiter) len() int {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.order.Len()
}
