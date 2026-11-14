package verify

import (
	"container/list"
	"sync"
	"time"
)

// admitCache remembers admit decisions only, per node key, for a short TTL
// (design decision 4). Denies are never stored, so a node that registers
// after being denied is admitted on its next attempt.
//
// Each entry records the tenant that admitted the key. The fan-out honors
// an entry only while that tenant is still one it would ask (release
// decision 10): a key admitted by a tenant that has since been deleted or
// suspended is denied at once, without waiting for the entry to expire.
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
	entries map[string]cacheEntry // node key -> entry
}

type cacheEntry struct {
	expiry time.Time
	tenant string
}

func newAdmitCache(ttl time.Duration, maxEntries int, now func() time.Time) *admitCache {
	return &admitCache{
		ttl:        ttl,
		maxEntries: maxEntries,
		now:        now,
		entries:    make(map[string]cacheEntry),
	}
}

// enabled reports whether caching is on (TTL and size both positive).
func (c *admitCache) enabled() bool {
	return c.ttl > 0 && c.maxEntries > 0
}

// admitted returns the tenant of nodeKey's unexpired admit, if any.
func (c *admitCache) admitted(nodeKey string) (string, bool) {
	if !c.enabled() {
		return "", false
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	e, ok := c.entries[nodeKey]
	if !ok {
		return "", false
	}

	if !c.now().Before(e.expiry) {
		delete(c.entries, nodeKey)

		return "", false
	}

	return e.tenant, true
}

// forget drops nodeKey's entry (its tenant is no longer eligible).
func (c *admitCache) forget(nodeKey string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	delete(c.entries, nodeKey)
}

// storeAdmit records an admit of nodeKey by tenant.
func (c *admitCache) storeAdmit(nodeKey, tenant string) {
	if !c.enabled() {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now()

	if _, exists := c.entries[nodeKey]; !exists && len(c.entries) >= c.maxEntries {
		for k, e := range c.entries {
			if !now.Before(e.expiry) {
				delete(c.entries, k)
			}
		}

		if len(c.entries) >= c.maxEntries {
			return
		}
	}

	c.entries[nodeKey] = cacheEntry{expiry: now.Add(c.ttl), tenant: tenant}
}

// len is the number of stored entries, expired ones included.
func (c *admitCache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()

	return len(c.entries)
}

// DefaultAttributionSize bounds the record of each node key's last
// admitting tenant.
const DefaultAttributionSize = 10000

// attribution remembers, per node key, the tenant that last admitted it,
// so a deny can name a deleting or suspended tenant (reason
// tenant_deleting or tenant_suspended) instead of a generic reason. It is
// never consulted to admit. It holds admitted keys only, so unknown keys
// cannot fill it, and it is bounded: the least recently admitted key is
// evicted first. It has no TTL: a stale entry only changes a deny's label.
type attribution struct {
	maxEntries int

	mu    sync.Mutex
	order *list.List               // front = most recently admitted; values are node keys
	byKey map[string]*list.Element // node key -> element
	owner map[string]string        // node key -> tenant
}

func newAttribution(maxEntries int) *attribution {
	return &attribution{
		maxEntries: maxEntries,
		order:      list.New(),
		byKey:      make(map[string]*list.Element),
		owner:      make(map[string]string),
	}
}

// record notes that tenant admitted nodeKey.
func (a *attribution) record(nodeKey, tenant string) {
	if a.maxEntries < 1 {
		return
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	if el, ok := a.byKey[nodeKey]; ok {
		a.order.MoveToFront(el)
		a.owner[nodeKey] = tenant

		return
	}

	for a.order.Len() >= a.maxEntries {
		oldest := a.order.Back()
		key, _ := oldest.Value.(string)
		a.order.Remove(oldest)
		delete(a.byKey, key)
		delete(a.owner, key)
	}

	a.byKey[nodeKey] = a.order.PushFront(nodeKey)
	a.owner[nodeKey] = tenant
}

// lastAdmitter returns the tenant that last admitted nodeKey, if recorded.
func (a *attribution) lastAdmitter(nodeKey string) (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()

	tenant, ok := a.owner[nodeKey]

	return tenant, ok
}

// len is the number of recorded keys.
func (a *attribution) len() int {
	a.mu.Lock()
	defer a.mu.Unlock()

	return a.order.Len()
}
