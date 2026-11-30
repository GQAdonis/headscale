package verify

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/go-logr/logr"
)

// DerperVerifyTimeout is the derper's own, fixed timeout for one
// verify-client-url call (tailscale.com/derp/derpserver). The fan-out's
// overall deadline must stay below it so the derper always receives an
// answer rather than timing out on its own.
const DerperVerifyTimeout = 5 * time.Second

// MaxCacheTTL bounds the admit cache TTL.
//
// It is not the whole revocation bound (security review 6.4, M1). The
// derper checks admission only when a client connects: a node removed from
// its tenant keeps any DERP session it already holds until it disconnects,
// and may reconnect from the admit cache for up to the TTL (default 10s,
// at most this value). headscale's /verify also admits every registered
// node, expired ones included (hscontrol/handlers.go, VerifyHandler), so
// expiring a node does not revoke relay access; deleting it does, at the
// next connect. To force re-verification of every session, restart the
// derper: kubectl -n controlplane-derp rollout restart deployment/derper.
const MaxCacheTTL = time.Minute

// Defaults for Config, used by the operator flags.
const (
	DefaultTenantTimeout = 2 * time.Second
	DefaultDeadline      = 4 * time.Second
	DefaultConcurrency   = 16
	DefaultCacheTTL      = 10 * time.Second
	DefaultCacheSize     = 10000
	// DefaultGlobalInflight caps concurrent fan-outs across all requests.
	DefaultGlobalInflight = 64
	// DefaultPerSourceRate and DefaultPerSourceBurst rate-limit decisions
	// per client address.
	DefaultPerSourceRate  = 2.0
	DefaultPerSourceBurst = 10
)

// Target is one tenant known to the fan-out: a Ready tenant's headscale
// /verify endpoint, or (Skip set) a tenant that must not be asked.
type Target struct {
	// Tenant is the tenant name (logs, metrics and deny attribution).
	Tenant string
	// URL is the full verify URL, http://headscale.tenant-<name>.svc:8080/verify.
	URL string
	// Skip, when set, marks a deleting or suspended tenant (release design
	// decision 10). It is never asked, its cached admits are not honored,
	// and its value (ReasonTenantDeleting or ReasonTenantSuspended) is the
	// deny reason for a key it last admitted.
	Skip string
}

// TenantLister lists the tenants to ask: every eligible Ready tenant, plus
// deleting or suspended tenants marked with Skip.
type TenantLister interface {
	ReadyTenants(ctx context.Context) ([]Target, error)
	// TenantEligible reports whether the one named tenant would be asked
	// now (it exists, is Ready, and is neither deleting nor suspended).
	// The cached-admit path uses it instead of listing every tenant
	// (threat model L10). An error means eligibility is unknown.
	TenantEligible(ctx context.Context, tenant string) (bool, error)
}

// Config bounds the fan-out.
type Config struct {
	// TenantTimeout bounds each tenant call.
	TenantTimeout time.Duration
	// Deadline bounds the whole decision; it must be below
	// DerperVerifyTimeout and at least TenantTimeout.
	Deadline time.Duration
	// Concurrency caps simultaneous tenant calls per decision.
	Concurrency int
	// CacheTTL is how long an admit is remembered; 0 disables the cache.
	CacheTTL time.Duration
	// CacheSize caps cached admits; 0 disables the cache.
	CacheSize int
	// GlobalInflight caps fan-outs in progress across every request
	// (security review 6.4, H2). A request arriving while it is reached is
	// denied immediately (reason overloaded) instead of queueing, so a flood
	// of unknown keys cannot grow goroutines and memory without bound.
	GlobalInflight int
	// PerSourceRate and PerSourceBurst rate-limit decisions per client
	// address; over the limit a request is denied without a fan-out
	// (reason rate_limited). Cached admits are limited too: the limiter
	// runs before the cache is consulted (threat model L10).
	PerSourceRate  float64
	PerSourceBurst int
}

// DefaultConfig returns the defaults above.
func DefaultConfig() Config {
	return Config{
		TenantTimeout:  DefaultTenantTimeout,
		Deadline:       DefaultDeadline,
		Concurrency:    DefaultConcurrency,
		CacheTTL:       DefaultCacheTTL,
		CacheSize:      DefaultCacheSize,
		GlobalInflight: DefaultGlobalInflight,
		PerSourceRate:  DefaultPerSourceRate,
		PerSourceBurst: DefaultPerSourceBurst,
	}
}

// ErrInvalidConfig is returned by Config.Validate.
var ErrInvalidConfig = errors.New("verify: invalid fan-out configuration")

// Validate checks the bounds the design requires.
func (c Config) Validate() error {
	switch {
	case c.TenantTimeout <= 0:
		return fmt.Errorf("%w: tenant timeout %s must be positive", ErrInvalidConfig, c.TenantTimeout)
	case c.Deadline < c.TenantTimeout:
		return fmt.Errorf("%w: deadline %s is shorter than the tenant timeout %s", ErrInvalidConfig, c.Deadline, c.TenantTimeout)
	case c.Deadline >= DerperVerifyTimeout:
		return fmt.Errorf("%w: deadline %s must be below the derper's %s verify timeout", ErrInvalidConfig, c.Deadline, DerperVerifyTimeout)
	case c.Concurrency < 1:
		return fmt.Errorf("%w: concurrency %d must be at least 1", ErrInvalidConfig, c.Concurrency)
	case c.CacheTTL < 0 || c.CacheTTL > MaxCacheTTL:
		return fmt.Errorf("%w: cache TTL %s outside 0-%s", ErrInvalidConfig, c.CacheTTL, MaxCacheTTL)
	case c.CacheSize < 0:
		return fmt.Errorf("%w: cache size %d must not be negative", ErrInvalidConfig, c.CacheSize)
	case c.GlobalInflight < 1:
		return fmt.Errorf("%w: global in-flight limit %d must be at least 1", ErrInvalidConfig, c.GlobalInflight)
	case !(c.PerSourceRate > 0): // written this way to reject NaN too
		return fmt.Errorf("%w: per-source rate %g must be positive", ErrInvalidConfig, c.PerSourceRate)
	case c.PerSourceBurst < 1:
		return fmt.Errorf("%w: per-source burst %d must be at least 1", ErrInvalidConfig, c.PerSourceBurst)
	}

	return nil
}

// Decision is the fan-out's answer for one request.
type Decision struct {
	// Allow is sent to the derper.
	Allow bool
	// Reason is one of the Reason* constants.
	Reason string
	// FailReason is set when Reason is ReasonFailClosed: the most severe
	// failure (an Outcome* failure kind).
	FailReason string
}

// Fanout decides admit requests by asking every Ready tenant. It is safe
// for concurrent use and serves as the /verify http.Handler.
type Fanout struct {
	lister   TenantLister
	client   *http.Client
	cfg      Config
	cache    *admitCache
	attrib   *attribution
	limiter  *sourceLimiter
	inflight chan struct{}
	metrics  *Metrics
	log      logr.Logger
	now      func() time.Time
	// shuffle reorders a copy of the targets before every fan-out, so no
	// tenant is always asked first or always queued last.
	shuffle func([]Target)
}

// NewHTTPClient returns the client for tenant calls: no proxy (tenant
// Services are cluster-internal and HTTP(S)_PROXY must not divert them),
// no redirects (a 3xx is a non-200 failure) and bounded idle connections.
// Per-call timeouts come from the request context.
func NewHTTPClient() *http.Client {
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: DefaultTenantTimeout}).DialContext,
		MaxIdleConns:          256,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: DefaultDeadline,
		DisableCompression:    true,
	}

	return &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// NewFanout validates cfg and returns a Fanout. A nil httpClient means
// NewHTTPClient().
func NewFanout(lister TenantLister, httpClient *http.Client, cfg Config, metrics *Metrics, log logr.Logger) (*Fanout, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	if lister == nil || metrics == nil {
		return nil, fmt.Errorf("%w: lister and metrics are required", ErrInvalidConfig)
	}

	if httpClient == nil {
		httpClient = NewHTTPClient()
	}

	return &Fanout{
		lister:   lister,
		client:   httpClient,
		cfg:      cfg,
		cache:    newAdmitCache(cfg.CacheTTL, cfg.CacheSize, time.Now),
		attrib:   newAttribution(DefaultAttributionSize),
		limiter:  newSourceLimiter(cfg.PerSourceRate, cfg.PerSourceBurst, DefaultMaxSources),
		inflight: make(chan struct{}, cfg.GlobalInflight),
		metrics:  metrics,
		log:      log,
		now:      time.Now,
		shuffle:  shuffleTargets,
	}, nil
}

func shuffleTargets(targets []Target) {
	//nolint:gosec // G404: spreads load across tenants; the order is not a secret.
	rand.Shuffle(len(targets), func(i, j int) { targets[i], targets[j] = targets[j], targets[i] })
}

// Decide applies the decision table (design decision 2):
//
//	at least one tenant admits          -> admit, outstanding calls cancelled
//	no admit, any timeout/error/non-200 -> deny, fail-closed metric
//	every tenant explicitly denies      -> deny
//	no Ready tenant                     -> deny
//
// Only eligible tenants are asked: a tenant with a deletion timestamp or
// spec.suspend is skipped (release design decision 10). When no eligible
// tenant admits and the key's last admitting tenant is a skipped one, the
// deny reason is tenant_deleting or tenant_suspended.
//
// A client over its per-Source rate is denied first (rate_limited), before
// the cache is consulted, so cached hits cannot be used to bypass the limit
// (threat model L10). An unexpired cached admit then short-circuits the
// fan-out while the tenant that admitted it is still eligible and Ready
// (checked for that one tenant, not by listing every tenant); otherwise the
// entry is dropped and the request is decided afresh. Denies are never
// cached (spec "Admit-only caching": a newly registered node is admitted on
// its next attempt). When GlobalInflight fan-outs are already running, the
// request is denied at once (overloaded); both denies are retried by the
// derper on reconnect.
func (f *Fanout) Decide(ctx context.Context, req Request) Decision {
	start := f.now()

	d := f.decide(ctx, req)

	f.metrics.Decisions.WithLabelValues(decisionLabel(d.Allow), d.Reason).Inc()

	// A failure still counts as fail-closed when the deny was attributed
	// to a deleting or suspended tenant.
	if d.FailReason != "" {
		f.metrics.FailClosed.WithLabelValues(d.FailReason).Inc()
	}

	f.metrics.Duration.Observe(f.now().Sub(start).Seconds())

	// Denies for deleting or suspended tenants are logged at info level so
	// the lifecycle is observable (scenarios LC-1 and the suspend
	// scenarios); they are bounded by the per-Source rate limit.
	logger := f.log.V(1)
	if d.Reason == ReasonTenantDeleting || d.Reason == ReasonTenantSuspended {
		logger = f.log
	}

	logger.Info("verify decision",
		"nodeKey", KeyPrefix(req.NodeKey),
		"decision", decisionLabel(d.Allow),
		"reason", d.Reason,
		"failReason", d.FailReason)

	return d
}

// splitTargets separates the tenants to ask from the skipped ones (tenant
// name -> skip reason).
func splitTargets(all []Target) ([]Target, map[string]string) {
	eligible := make([]Target, 0, len(all))
	skipped := map[string]string{}

	for _, t := range all {
		if t.Skip != "" {
			skipped[t.Tenant] = t.Skip

			continue
		}

		eligible = append(eligible, t)
	}

	return eligible, skipped
}

// cachedAdmit reports whether nodeKey has a cached admit whose tenant is
// still asked. Only that one tenant is looked up (an indexed read of the
// informer cache, no list or copy of every Tenant). An entry from a tenant
// that is no longer eligible (or no longer exists, or whose eligibility
// cannot be read) is dropped, so the request falls through to the fan-out,
// which fails closed when tenants cannot be listed.
func (f *Fanout) cachedAdmit(ctx context.Context, nodeKey string) bool {
	tenant, ok := f.cache.admitted(nodeKey)
	if !ok {
		return false
	}

	eligible, err := f.lister.TenantEligible(ctx, tenant)
	if err == nil && eligible {
		return true
	}

	f.cache.forget(nodeKey)

	return false
}

// attribute turns a deny into tenant_deleting or tenant_suspended when the
// key's last admitting tenant is skipped. The attribution never admits.
func (f *Fanout) attribute(d Decision, nodeKey string, skipped map[string]string) Decision {
	if d.Allow || len(skipped) == 0 {
		return d
	}

	tenant, ok := f.attrib.lastAdmitter(nodeKey)
	if !ok {
		return d
	}

	if reason, isSkipped := skipped[tenant]; isSkipped {
		d.Reason = reason
	}

	return d
}

func (f *Fanout) decide(ctx context.Context, req Request) Decision {
	if !f.limiter.allow(req.Source, f.now()) {
		return Decision{Reason: ReasonRateLimited}
	}

	if f.cachedAdmit(ctx, req.NodeKey) {
		return Decision{Allow: true, Reason: ReasonCache}
	}

	select {
	case f.inflight <- struct{}{}:
		defer func() { <-f.inflight }()
	default:
		return Decision{Reason: ReasonOverloaded}
	}

	ctx, cancel := context.WithTimeout(ctx, f.cfg.Deadline)
	defer cancel()

	all, err := f.lister.ReadyTenants(ctx)
	if err != nil {
		f.log.Error(err, "list Ready tenants for /verify; denying (fail closed)")

		return Decision{Reason: ReasonFailClosed, FailReason: OutcomeTenantList}
	}

	// splitTargets copies, so shuffling never reorders the lister's slice.
	targets, skipped := splitTargets(all)
	if len(targets) == 0 {
		return f.attribute(Decision{Reason: ReasonNoTenants}, req.NodeKey, skipped)
	}

	f.shuffle(targets)

	d, admitter := f.fanOut(ctx, req, targets)
	if d.Allow {
		f.cache.storeAdmit(req.NodeKey, admitter)
		f.attrib.record(req.NodeKey, admitter)

		return d
	}

	return f.attribute(d, req.NodeKey, skipped)
}

// fanOut calls targets with at most cfg.Concurrency calls in flight and
// returns as soon as the outcome is decided, with the admitting tenant on
// an admit. Every goroutine it starts has exited when it returns.
func (f *Fanout) fanOut(ctx context.Context, req Request, targets []Target) (Decision, string) {
	ctx, cancel := context.WithCancel(ctx)

	var wg sync.WaitGroup

	// Cancel first, then wait: outstanding calls are cancelled on an early
	// admit and no goroutine outlives the decision.
	defer func() {
		cancel()
		wg.Wait()
	}()

	body := req.body()
	// Buffered for every target so workers never block after an early return.
	results := make(chan tenantResult, len(targets))
	slots := make(chan struct{}, f.cfg.Concurrency)

	wg.Add(1)

	go func() {
		defer wg.Done()

		for _, t := range targets {
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				return
			}

			wg.Add(1)

			go func(t Target) {
				defer wg.Done()
				defer func() { <-slots }()

				outcome := f.call(ctx, t, body)

				// Counted here, once per dispatched call, not where the
				// result is collected (W-17): a decision that returns early
				// (first admit, overall deadline) never collects the
				// remaining results, but those calls were still made. The
				// deferred wg.Wait in fanOut makes every count land before
				// Decide returns.
				f.metrics.TenantCalls.WithLabelValues(outcome).Inc()

				results <- tenantResult{tenant: t.Tenant, outcome: outcome}
			}(t)
		}
	}()

	return f.collect(ctx, req, results, len(targets))
}

// collect receives up to total results and applies the decision table. When
// ctx ends first, results already buffered are drained without blocking
// before the remaining tenants are charged as timeouts: an admit that
// arrived before the deadline wins even when select would otherwise pick
// ctx.Done (Go chooses pseudo-randomly between ready cases).
func (f *Fanout) collect(ctx context.Context, req Request, results <-chan tenantResult, total int) (Decision, string) {
	tally := resultTally{failures: map[string]int{}}

	for tally.received < total {
		select {
		case res := <-results:
			if f.tallyResult(&tally, res, req) {
				return Decision{Allow: true, Reason: ReasonTenantAdmit}, res.tenant
			}
		case <-ctx.Done():
			// The overall deadline (or the derper hanging up) ends the
			// decision. Take what has already arrived, then count tenants
			// that have not answered as timeouts.
			if admitter, ok := f.drainBuffered(&tally, results, req, total); ok {
				return Decision{Allow: true, Reason: ReasonTenantAdmit}, admitter
			}

			tally.failures[OutcomeTimeout] += total - tally.received
			tally.received = total
		}
	}

	if len(tally.failures) > 0 {
		return Decision{Reason: ReasonFailClosed, FailReason: worstFailure(tally.failures)}, ""
	}

	return Decision{Reason: ReasonAllDeny}, ""
}

// resultTally accumulates the answers received so far.
type resultTally struct {
	received int
	failures map[string]int
}

// drainBuffered takes every result already buffered in results without
// blocking; it returns the admitting tenant if one of them admits.
func (f *Fanout) drainBuffered(tally *resultTally, results <-chan tenantResult, req Request, total int) (string, bool) {
	for tally.received < total {
		select {
		case res := <-results:
			if f.tallyResult(tally, res, req) {
				return res.tenant, true
			}
		default:
			return "", false
		}
	}

	return "", false
}

// tallyResult records one answer; it reports whether the answer admits.
func (f *Fanout) tallyResult(tally *resultTally, res tenantResult, req Request) bool {
	tally.received++

	switch res.outcome {
	case OutcomeAdmit:
		f.recordAdmit(res.tenant, req)

		return true
	case OutcomeDeny:
	default:
		tally.failures[res.outcome]++
	}

	return false
}

// tenantResult is one tenant's answer.
type tenantResult struct {
	tenant  string
	outcome string
}

// recordAdmit makes any-admit-wins observable (security review 6.4, M5;
// accepted risk A2): a node key admitted by a tenant other than its own
// shows up as an unexpected tenant in the per-tenant counter and the log.
func (f *Fanout) recordAdmit(tenant string, req Request) {
	f.metrics.TenantAdmits.WithLabelValues(tenant).Inc()
	f.log.Info("verify admit", "tenant", tenant, "nodeKey", KeyPrefix(req.NodeKey))
}

// worstFailure picks the label for a fail-closed decision.
func worstFailure(failures map[string]int) string {
	for _, kind := range []string{OutcomeTimeout, OutcomeStatus, OutcomeError} {
		if failures[kind] > 0 {
			return kind
		}
	}

	return OutcomeError
}

// call asks one tenant and classifies the answer.
func (f *Fanout) call(ctx context.Context, t Target, body []byte) string {
	ctx, cancel := context.WithTimeout(ctx, f.cfg.TenantTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.URL, bytes.NewReader(body))
	if err != nil {
		f.log.V(1).Info("tenant /verify request", "tenant", t.Tenant, "error", err.Error())

		return OutcomeError
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := f.client.Do(req)
	if err != nil {
		return f.transportOutcome(t, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, MaxBodyBytes))
		f.log.V(1).Info("tenant /verify status", "tenant", t.Tenant, "status", resp.StatusCode)

		return OutcomeStatus
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxBodyBytes+1))
	if err != nil {
		return f.transportOutcome(t, err)
	}

	if len(raw) > MaxBodyBytes {
		f.log.V(1).Info("tenant /verify response too large", "tenant", t.Tenant)

		return OutcomeError
	}

	allow, err := parseResponse(raw)
	if err != nil {
		f.log.V(1).Info("tenant /verify response", "tenant", t.Tenant, "error", err.Error())

		return OutcomeError
	}

	if allow {
		return OutcomeAdmit
	}

	return OutcomeDeny
}

func (f *Fanout) transportOutcome(t Target, err error) string {
	outcome := OutcomeError

	var netErr net.Error

	switch {
	case errors.Is(err, context.Canceled):
		// Cancelled by the decision (an early admit) or by the derper
		// hanging up; not a tenant failure.
		outcome = OutcomeCancelled
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()):
		outcome = OutcomeTimeout
	}

	// Transport errors name the method and URL, never the body, so the
	// node key cannot leak through them.
	f.log.V(1).Info("tenant /verify call failed", "tenant", t.Tenant, "outcome", outcome, "error", err.Error())

	return outcome
}

func decisionLabel(allow bool) string {
	if allow {
		return DecisionAdmit
	}

	return DecisionDeny
}
