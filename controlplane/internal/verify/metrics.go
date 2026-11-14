package verify

import (
	"fmt"

	"github.com/prometheus/client_golang/prometheus"
)

// Decision labels: decision is "admit" or "deny"; reason says why.
const (
	DecisionAdmit = "admit"
	DecisionDeny  = "deny"

	// ReasonTenantAdmit: at least one tenant admitted the node key.
	ReasonTenantAdmit = "tenant_admit"
	// ReasonCache: an unexpired cached admit.
	ReasonCache = "cache"
	// ReasonAllDeny: every Ready tenant explicitly denied.
	ReasonAllDeny = "all_deny"
	// ReasonFailClosed: no tenant admitted and at least one call failed.
	ReasonFailClosed = "fail_closed"
	// ReasonNoTenants: no tenant is Ready.
	ReasonNoTenants = "no_tenants"
	// ReasonMalformed: the request was rejected before any fan-out.
	ReasonMalformed = "malformed"
	// ReasonRateLimited: the client address exceeded its per-Source rate;
	// denied without a fan-out.
	ReasonRateLimited = "rate_limited"
	// ReasonOverloaded: GlobalInflight fan-outs were already running;
	// denied at once without queueing.
	ReasonOverloaded = "overloaded"
	// ReasonTenantDeleting: no eligible tenant admitted, and the node key
	// was last admitted by a tenant that is now being deleted (design
	// decision 10).
	ReasonTenantDeleting = "tenant_deleting"
	// ReasonTenantSuspended: no eligible tenant admitted, and the node key
	// was last admitted by a tenant that is now suspended.
	ReasonTenantSuspended = "tenant_suspended"
)

// Tenant call outcomes; the failure kinds double as fail-closed reasons.
const (
	OutcomeAdmit   = "admit"
	OutcomeDeny    = "deny"
	OutcomeTimeout = "timeout"
	OutcomeStatus  = "status"
	OutcomeError   = "error"
	// OutcomeCancelled is a call cancelled before it answered because the
	// decision was already reached (an early admit) or the derper hung up.
	// It is a tenant-call outcome only, never a fail-closed reason.
	OutcomeCancelled = "cancelled"
	// OutcomeTenantList is a fail-closed reason only: Ready tenants could
	// not be listed.
	OutcomeTenantList = "tenant_list"
)

// Metrics are the /verify fan-out's Prometheus series. Labels are bounded
// enums, except the tenant label of TenantAdmits, which is bounded by the
// number of Tenants. Node keys are never labels.
type Metrics struct {
	// Decisions counts answers sent to the derper. A deny for a key whose
	// last admitting tenant is deleting or suspended carries reason
	// tenant_deleting or tenant_suspended instead of all_deny, no_tenants
	// or fail_closed (a fail-closed cause still counts in FailClosed).
	//
	// sum(rate(controlplane_verify_decisions_total{decision="deny",reason=~"tenant_deleting|tenant_suspended"}[5m]))
	//
	// sum by (decision, reason) (rate(controlplane_verify_decisions_total[5m]))
	Decisions *prometheus.CounterVec
	// FailClosed counts denies caused by a failed or timed-out tenant call
	// (one per decision, labelled by the most severe failure).
	//
	// Alert: rate(controlplane_verify_fail_closed_total[5m]) > 0 for 10m
	FailClosed *prometheus.CounterVec
	// TenantCalls counts individual tenant /verify calls by outcome, one
	// per call dispatched, including calls cancelled because the decision
	// was reached early (outcome cancelled) or cut off by the overall
	// deadline (W-17). Tenants never dispatched before the decision are not
	// calls and are not counted.
	//
	// sum by (outcome) (rate(controlplane_verify_tenant_calls_total[5m]))
	TenantCalls *prometheus.CounterVec
	// TenantAdmits counts admits by the tenant that admitted (security
	// review 6.4, M5). Any Ready tenant's admit wins (accepted risk A2), so
	// an admit by a tenant that should not know a key is visible here.
	//
	// sum by (tenant) (rate(controlplane_verify_tenant_admits_total[5m]))
	TenantAdmits *prometheus.CounterVec
	// Duration observes the time to decide, cache hits included.
	//
	// histogram_quantile(0.99, sum by (le) (rate(controlplane_verify_decision_duration_seconds_bucket[5m])))
	Duration prometheus.Histogram
}

// NewMetrics creates the series and registers them with reg (the
// controller-runtime registry in the operator, a fresh registry in tests).
func NewMetrics(reg prometheus.Registerer) (*Metrics, error) {
	m := &Metrics{
		Decisions: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "controlplane_verify_decisions_total",
			Help: "DERP client admission decisions answered by the /verify fan-out.",
		}, []string{"decision", "reason"}),
		FailClosed: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "controlplane_verify_fail_closed_total",
			Help: "DERP admissions denied because a tenant /verify call failed or timed out (fail closed).",
		}, []string{"reason"}),
		TenantCalls: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "controlplane_verify_tenant_calls_total",
			Help: "Tenant headscale /verify calls made by the fan-out, by outcome.",
		}, []string{"outcome"}),
		TenantAdmits: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "controlplane_verify_tenant_admits_total",
			Help: "DERP client admissions granted by the /verify fan-out, by the tenant whose headscale admitted the node key.",
		}, []string{"tenant"}),
		Duration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "controlplane_verify_decision_duration_seconds",
			Help:    "Time taken to answer a DERP client admission request.",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2, 4},
		}),
	}

	for _, c := range []prometheus.Collector{m.Decisions, m.FailClosed, m.TenantCalls, m.TenantAdmits, m.Duration} {
		if err := reg.Register(c); err != nil {
			return nil, fmt.Errorf("register verify metrics: %w", err)
		}
	}

	return m, nil
}
