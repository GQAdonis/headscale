# Metrics

Each tenant's headscale serves Prometheus metrics, and the operator serves its own, including the DERP verification
counters. Per-tenant series are told apart by a `tenant` label.

## Tenant metrics

Each tenant instance serves `/metrics` on port 9090. The tenant's Service `headscale` exposes it as port `metrics` and
carries:

- the label `tenant=<name>` (plain `tenant`, in addition to `tenancy.know-me.tools/tenant=<name>`), and
- the annotations `prometheus.io/scrape: "true"`, `prometheus.io/port: "9090"` and `prometheus.io/path: /metrics`.

Without the Prometheus Operator, configure your own Prometheus scrape of Services that honors those annotations, and map
the Service label `tenant` into a series label with a relabel rule so that tenants can be told apart.

### ServiceMonitor component

With the Prometheus Operator installed, add the component `deploy/components/monitoring` to your overlay.
`deploy/overlays/dev-monitoring` is the dev overlay plus this component; it is separate because the dev cluster has no
ServiceMonitor CRD and applying one there fails.

The component creates ServiceMonitor `controlplane-system/headscale-tenants`. It selects, across all namespaces, only
Services that

- are labelled `app.kubernetes.io/name=headscale`, and
- carry both the `tenant` and `tenancy.know-me.tools/tenant` labels.

A Service without a `tenant` label is not selected. It scrapes port `metrics`, path `/metrics`, every 30 seconds over
HTTP, copies the Service label `tenant` onto every scraped series as `tenant`, and drops targets with an empty tenant.
Your Prometheus must be set to pick up ServiceMonitors from `controlplane-system`.

```promql
sum by (tenant) (rate(headscale_mapresponse_sent_total[5m]))
```

The series names are headscale's own, prefixed `headscale_`; the query above is one example. See the
[debug reference](../ref/debug.md) for the metrics and debug endpoint.

### Letting Prometheus reach the tenants

Tenant namespaces are default-deny. Port 9090 is admitted only from namespaces matching the operator flag
`--monitoring-namespace-selector` (default `tenancy.know-me.tools/metrics-scraper=true`; it must not be empty). Label
your Prometheus namespace:

```sh
kubectl label namespace monitoring tenancy.know-me.tools/metrics-scraper=true
```

!!! warning "The label grants access to every tenant's metrics port"

    Any namespace that carries the label can reach port 9090 of every tenant instance, including headscale's `/debug`
    handlers on that port. headscale restricts most `/debug` paths to loopback and CGNAT sources, but `/debug/statsviz`
    also admits private RFC 1918 sources, so it is reachable from admitted pods (runtime statistics only). The label is
    not fenced against being set by other namespace administrators. Label only namespaces you trust.

## Operator metrics

The operator serves controller-runtime metrics and the verification metrics on `:8080` (`--metrics-bind-address`; `0`
disables) over plain HTTP, without authentication. Service `controlplane-operator-metrics` (port `metrics`, 8080) selects
both replicas. NetworkPolicy `controlplane-operator-ingress` admits port 8080 only from namespaces with the same
`metrics-scraper` label. No ServiceMonitor for the operator ships; scrape that Service yourself.

With two replicas, counters are per pod. Sum them across pods (`sum by (...)`) to get cluster totals.

### Verification metrics

| Metric                                            | Labels                                       | Meaning                                                              |
| ------------------------------------------------- | -------------------------------------------- | -------------------------------------------------------------------- |
| `controlplane_verify_decisions_total`             | `decision` (`admit`, `deny`), `reason`       | Admission decisions answered for the derper.                         |
| `controlplane_verify_fail_closed_total`           | `reason` (`timeout`, `status`, `error`, `tenant_list`) | Denies because a tenant call failed or the tenant list failed. |
| `controlplane_verify_tenant_calls_total`          | `outcome` (`admit`, `deny`, `timeout`, `status`, `error`) | Tenant `/verify` calls by outcome.                |
| `controlplane_verify_tenant_admits_total`         | `tenant`                                     | Admits by the tenant whose headscale admitted the node key.          |
| `controlplane_verify_decision_duration_seconds`   |                                              | Histogram of decision latency.                                       |

The decision `reason` values are listed on [Shared DERP](derp.md#decision-table). Useful checks:

```promql
sum by (reason) (rate(controlplane_verify_decisions_total{decision="deny"}[5m]))
sum(rate(controlplane_verify_decisions_total{decision="deny",reason=~"tenant_deleting|tenant_suspended"}[5m]))
sum by (tenant) (increase(controlplane_verify_tenant_admits_total[1h]))
```

A rising `rate_limited` after a derper restart means clients behind a shared address are reconnecting; a sustained
`overloaded` means more concurrent verifications than `--verify-global-inflight`; any `fail_closed` means a Ready
tenant's headscale did not answer in time. An admit attributed to a tenant that should not have that node key is the
signal that a compromised tenant is opening the relay.

The operator also writes a log line per decision with the tenant and a node key prefix. Keys and passwords are never
logged.
