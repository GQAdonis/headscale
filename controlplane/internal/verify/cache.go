package verify

import (
	"sync"
	"time"
)

// admitCache remembers admit decisions only, per node key, for a short TTL
// (design decision 4). Denies are never stored, so a node that registers
// after being denied is admitted on its next attempt.
//
// The TTL bounds reconnects only (security review 6.4, M1): a key removed
// from its tenant may reconnect from the cache until its entry expires, but
// the derper verifies a client only when it connects, so a session already
// established survives the removal until it disconnects, cache or not. See
// MaxCacheTTL for the full bound and how to force re-verification.
//
// The cache is bounded: when full, expired entries are swept and, if it is
// still full, the new admit is simply not cached (the next request fans out
// again). It never evicts live entries early, so its size cannot be used to
// flush other keys' entries.
type admitCache struct {
	ttl        time.Duration
	maxEntries int
	now        func() time.Time

	mu      sync.Mutex
	entries map[string]time.Time // node key -> expiry
}

func newAdmitCache(ttl time.Duration, maxEntries int, now func() time.Time) *admitCache {
	return &admitCache{
		ttl:        ttl,
		maxEntries: maxEntries,
		now:        now,
		entries:    make(map[string]time.Time),
	}
}

// enabled reports whether caching is on (TTL and size both positive).
func (c *admitCache) enabled() bool {
	return c.ttl > 0 && c.maxEntries > 0
}

// admitted reports whether nodeKey has an unexpired admit.
func (c *admitCache) admitted(nodeKey string) bool {
	if !c.enabled() {
		return false
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	expiry, ok := c.entries[nodeKey]
	if !ok {
		return false
	}

	if !c.now().Before(expiry) {
		delete(c.entries, nodeKey)

		return false
	}

	return true
}

// storeAdmit records an admit for nodeKey.
func (c *admitCache) storeAdmit(nodeKey string) {
	if !c.enabled() {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now()

	if _, exists := c.entries[nodeKey]; !exists && len(c.entries) >= c.maxEntries {
		for k, expiry := range c.entries {
			if !now.Before(expiry) {
				delete(c.entries, k)
			}
		}

		if len(c.entries) >= c.maxEntries {
			return
		}
	}

	c.entries[nodeKey] = now.Add(c.ttl)
}

// len is the number of stored entries, expired ones included.
func (c *admitCache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()

	return len(c.entries)
}
