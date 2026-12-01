# Final cross-model review triage (lead, 2026-11-12)

Judge: moonshot/k3.1-pro-highspeed via liter-llm; 8 slices of the branch diff main...HEAD (tests/generated excluded); all sycophancy screens PASS.

| # | Slice | Finding | Verdict | Action |
|---|---|---|---|---|
| 1 | controller-a | expired pre-auth key re-minted vs spec "Idempotent reconcile" | Spec/decision conflict | Amend tenant-instance spec to the operator decision of 2026-11-11 (consumed kept, expired-unused re-minted) |
| 2 | controller-b | RouteReady from stale generation / other controller's parent status | VALID | Require ObservedGeneration == Generation and ControllerName match |
| 3 | verify | buffered admit lost when ctx.Done wins the select | VALID | Drain buffered results before timing out |
| 4 | verify | parseResponse accepts trailing JSON | VALID | Require EOF after the single value |
| 5 | pgprovision | unstamped-DB recovery vs M4 | FALSE POSITIVE | NM1 (rereview 6.6) intentionally added recovery only for a DB owned by the role stamped with this UID |
| 6 | pgprovision | capacity check not serialized across replicas | VALID | Advisory transaction lock around count + CREATE ROLE |
| 7 | api-exec | missing DeepCopyObject | FALSE POSITIVE | zz_generated excluded from slice; build/vet/test pass |
| 8 | deploy-base | operator can remove tenant label to dodge tenant-service-type, then restore | VALID | VAP: on UPDATE the operator may not change or remove an already-set tenant label or UID |
| 9 | deploy-components | use `__namespace__` | FALSE POSITIVE | envtest proved `__namespace__` never resolves (fail-open); `namespace` is correct (32b18637) |
