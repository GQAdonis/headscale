package ipam

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
)

// AnnotationPool records the pool fingerprint on the ledger ConfigMap.
const AnnotationPool = "tenancy.know-me.tools/address-pool"

// ErrLedgerCorrupt is returned when a ledger entry cannot be decoded. Manual
// edits to the ledger are unsupported.
var ErrLedgerCorrupt = errors.New("address ledger is corrupt")

// MaxReleasedAtSkew is how far in the future a quarantine record's
// releasedAt may lie before the ledger is treated as corrupt (threat model
// L7). The operator writes releasedAt from its own clock, so only clock
// skew between replicas can put it ahead; a record further ahead would
// withhold its prefixes for that much longer, forever if far enough.
//
// The check fails closed for the whole cluster: one record past the limit
// makes every allocation and release refuse the ledger until it is
// repaired. Five minutes (security review R-05b, raised from one) keeps
// that from firing on the skew of an unsynchronised node, NTP stepping
// after a VM resume or a lagging replica, while still bounding how much a
// record can extend its own quarantine (5 minutes against the 720h
// default). Keep node clocks synchronised; skew beyond this is a fault the
// ledger reports as ErrLedgerCorrupt.
const MaxReleasedAtSkew = 5 * time.Minute

// Allocation is the pair of prefixes held by one tenant.
type Allocation struct {
	IPv4 netip.Prefix `json:"ipv4"`
	IPv6 netip.Prefix `json:"ipv6"`
}

// IsZero reports whether neither prefix is set.
func (a Allocation) IsZero() bool {
	return !a.IPv4.IsValid() && !a.IPv6.IsValid()
}

func (a Allocation) prefixes() []netip.Prefix {
	var out []netip.Prefix
	if a.IPv4.IsValid() {
		out = append(out, a.IPv4)
	}

	if a.IPv6.IsValid() {
		out = append(out, a.IPv6)
	}

	return out
}

// quarantineKeyPrefix starts the ledger key of every quarantine record:
// quarantine.<tenant>.<seq>. Tenant names are RFC 1123 DNS labels (CEL on
// the Tenant CRD), which never contain '.', so a record key can never equal
// a tenant key. Ledgers written before quarantine existed hold no such key
// and decode unchanged.
const quarantineKeyPrefix = "quarantine."

// QuarantineRecord is one released allocation. Both prefixes stay
// unavailable for reallocation until ReleasedAt plus the quarantine.
type QuarantineRecord struct {
	Tenant     string       `json:"tenant"`
	IPv4       netip.Prefix `json:"ipv4"`
	IPv6       netip.Prefix `json:"ipv6"`
	ReleasedAt time.Time    `json:"releasedAt"`
}

func (r QuarantineRecord) allocation() Allocation {
	return Allocation{IPv4: r.IPv4, IPv6: r.IPv6}
}

// active reports whether the record still withholds its prefixes at now. A
// quarantine of 0 disables quarantine, so no record is ever active.
func (r QuarantineRecord) active(now time.Time, quarantine time.Duration) bool {
	return quarantine > 0 && now.Before(r.ReleasedAt.Add(quarantine))
}

// ledger is the decoded ledger ConfigMap.
type ledger struct {
	// allocs maps tenant name to its live allocation.
	allocs map[string]Allocation
	// records maps a quarantine record's ConfigMap key to the record.
	records map[string]QuarantineRecord
}

// decodeLedger reads every tenant entry from the ledger ConfigMap. Keys are
// tenant names; values are JSON-encoded Allocations. Quarantine records are
// not tenant entries and are left out.
func decodeLedger(cm *corev1.ConfigMap) (map[string]Allocation, error) {
	l, err := decodeLedgerAll(cm)
	if err != nil {
		return nil, err
	}

	return l.allocs, nil
}

// decodeLedgerAll reads tenant entries and quarantine records.
func decodeLedgerAll(cm *corev1.ConfigMap) (ledger, error) {
	l := ledger{
		allocs:  make(map[string]Allocation, len(cm.Data)),
		records: map[string]QuarantineRecord{},
	}

	for key, raw := range cm.Data {
		if strings.HasPrefix(key, quarantineKeyPrefix) {
			r, err := decodeRecord(key, raw)
			if err != nil {
				return ledger{}, err
			}

			l.records[key] = r

			continue
		}

		var a Allocation
		if err := json.Unmarshal([]byte(raw), &a); err != nil {
			return ledger{}, fmt.Errorf("%w: entry %q: %w", ErrLedgerCorrupt, key, err)
		}

		if !a.IPv4.IsValid() || !a.IPv6.IsValid() {
			return ledger{}, fmt.Errorf("%w: entry %q lacks a prefix", ErrLedgerCorrupt, key)
		}

		l.allocs[key] = a
	}

	return l, nil
}

// checkReleaseTimes refuses a ledger holding a quarantine record released
// more than MaxReleasedAtSkew after now.
func checkReleaseTimes(l ledger, now time.Time) error {
	limit := now.Add(MaxReleasedAtSkew)

	for key, r := range l.records {
		if r.ReleasedAt.After(limit) {
			return fmt.Errorf("%w: quarantine record %q has releasedAt %s, more than %s after now (%s)",
				ErrLedgerCorrupt, key, r.ReleasedAt.UTC().Format(time.RFC3339), MaxReleasedAtSkew,
				now.UTC().Format(time.RFC3339))
		}
	}

	return nil
}

// decodeRecord decodes the quarantine record stored under key and checks
// that it names the tenant its key names and holds both prefixes.
func decodeRecord(key, raw string) (QuarantineRecord, error) {
	var r QuarantineRecord
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		return QuarantineRecord{}, fmt.Errorf("%w: quarantine record %q: %w", ErrLedgerCorrupt, key, err)
	}

	tenant, _, ok := strings.Cut(strings.TrimPrefix(key, quarantineKeyPrefix), ".")
	switch {
	case !ok || tenant == "" || tenant != r.Tenant:
		return QuarantineRecord{}, fmt.Errorf("%w: quarantine record %q names tenant %q", ErrLedgerCorrupt, key, r.Tenant)
	case !r.IPv4.IsValid() || !r.IPv6.IsValid():
		return QuarantineRecord{}, fmt.Errorf("%w: quarantine record %q lacks a prefix", ErrLedgerCorrupt, key)
	case r.ReleasedAt.IsZero():
		return QuarantineRecord{}, fmt.Errorf("%w: quarantine record %q lacks releasedAt", ErrLedgerCorrupt, key)
	}

	return r, nil
}

func encodeRecord(r QuarantineRecord) (string, error) {
	b, err := json.Marshal(r)
	if err != nil {
		return "", fmt.Errorf("encode quarantine record: %w", err)
	}

	return string(b), nil
}

// nextQuarantineKey returns the first quarantine.<tenant>.<n> key not in
// data. A tenant name may be reused, so one name can hold several records.
func nextQuarantineKey(tenant string, data map[string]string) string {
	for n := 0; ; n++ {
		key := quarantineKeyPrefix + tenant + "." + strconv.Itoa(n)
		if _, taken := data[key]; !taken {
			return key
		}
	}
}

// pruneExpired deletes from data every record that no longer withholds its
// prefixes at now.
func pruneExpired(data map[string]string, records map[string]QuarantineRecord, now time.Time, quarantine time.Duration) {
	for key, r := range records {
		if !r.active(now, quarantine) {
			delete(data, key)
		}
	}
}

func encodeAllocation(a Allocation) (string, error) {
	b, err := json.Marshal(a)
	if err != nil {
		return "", fmt.Errorf("encode allocation: %w", err)
	}

	return string(b), nil
}

// ErrOverlap is returned by CheckDisjoint.
var ErrOverlap = errors.New("tenant prefixes overlap")

// CheckDisjoint returns an error naming the first pair of tenants whose
// prefixes overlap, or nil when every prefix is disjoint from every other.
// Tests and the e2e harness use it as the disjointness oracle.
func CheckDisjoint(allocs map[string]Allocation) error {
	names := make([]string, 0, len(allocs))
	for name := range allocs {
		names = append(names, name)
	}

	sort.Strings(names)

	for i, a := range names {
		for _, b := range names[i+1:] {
			for _, pa := range allocs[a].prefixes() {
				for _, pb := range allocs[b].prefixes() {
					if pa.Overlaps(pb) {
						return fmt.Errorf("%w: %s %s and %s %s", ErrOverlap, a, pa, b, pb)
					}
				}
			}
		}
	}

	return nil
}
