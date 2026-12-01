# Security review: tenant lifecycle (task 6.3, lifecycle-acceptance)

- **Author:** security-reviewer (claude-opus-5-5, separate context), 2026-11-14. Read-only; saved by the lead.
- **Scope:** `7f83cd05..a7bcdd8f`, read from the working tree (nothing built or run).
- **Result:** 0 BLOCKING, 0 HIGH, 2 MEDIUM, 10 LOW.
- **Not confirmed:** the Postgres behaviour R-02 relies on was not checked against a running server. SEC-11b is the check.

## Verdicts L1–L15

| ID | Verdict | Evidence or residual |
|---|---|---|
| L1 | Accepted, holds | `drop.go:145-151,196`; remanence is A11 |
| L2 | Closed (sentinel) | `delete_hardening.go:55-120`; R-03, R-04 |
| L3 | Partial | `drop.go:102-115`; R-01 |
| L4 | Partial | `drop.go:242-303`; R-02 |
| L5 | Closed | `delete_hardening.go:193-207`, `delete.go:149-190`; R-06 doc |
| L6 | Closed for delete; suspend by design | `delete.go:202-205`, `login.go`; R-10 |
| L7 | Closed for the stated items | `ledger.go:136-169`, `delete.go:528-545`; R-05 |
| L8 | Accepted / document | plus the prefix-release interplay after an emergency finalizer removal |
| L9 | Accepted | — |
| L10 | Closed | `fanout.go:311-370`, `lister.go:94-110` |
| L11 | Accepted (A4/A13) | — |
| L12 | Document | — |
| L13 | Closed in code | needs LC-4/LC-5 PASS |
| L14 | Closed | `image.go:53-73`; R-12 |
| L15 | Informational; no over-grant | `role.yaml`, `tenant-workload/role.yaml:82-89` |

## Findings

- **R-01 MEDIUM: a forged foreign-looking DB stamp wedges the tenant's own purge** (`drop.go:103,117-120`; `delete.go:412-416`).
  - **Attack:** role `hs_alpha` comments its own DB with a prefixed foreign UID. Drop returns `ErrRoleOwnsRetainedDatabase` and drops nothing, and PurgeFailed repeats forever.
  - **Why the fix is safe:** `checkOwnership` never allows a UID2 role to own a UID1 DB, so this state cannot be legitimate.
  - **Fix:** when our role is stamped and owns the DB, drop it, setting `DatabaseStampForged` and a Warning event. Add SEC-10b.
- **R-02 MEDIUM: a peer tenant blocks another tenant's role drop** (`drop.go:67,278-302`; `admin.go:155-182`). After granting to `hs_alpha`, bravo either:
  - **(a)** sets `ALLOW_CONNECTIONS false`, which removes the DB from the dependency list, so `DROP ROLE` fails 2BP01; or
  - **(b)** sets `default_transaction_read_only = on` on its DB, which makes `DROP OWNED` fail.

  The superuser is opening sessions under GUCs the tenant controls. **Fix:**
  1. Pin the startup parameters `default_transaction_read_only=off` and `search_path=pg_catalog`.
  2. Remove the `datallowconn` filter: temporarily allow connections as superuser, then restore; or fail naming the DB.
  3. Name the blocking DB in PurgeFailed.
  4. Add SEC-11b.
- **R-03 LOW: the L2 guard checks the policy's shape, not its effect.** `matchConditions`, `excludeResourceRules`, selectors and validations are not checked. **Fix:** require those to be empty and the rule-5 expression present, and check at startup.
- **R-04 LOW: the guard runs after the irreversible step 1** (`delete.go:320-329` vs `:475`), so a broken guard leaves a half-purged tenant. **Fix:** check the guard before `purgeDatabase` when the owned namespace exists. SEC-13 then requires the DB to be intact.
- **R-05 LOW, L7 residuals:**
  - **(a)** a deleted allocation key passes step 3 with no quarantine record;
  - **(b)** replica clock skew beyond 1 minute fails closed cluster-wide.

  **Fix:** require a matching quarantine record when status lists prefixes, and document or raise the skew limit.
- **R-06 LOW: stale API doc on the `purge-after` annotation** (`tenant_types.go:180-185`).
- **R-07 LOW (harness): a key Secret can survive an abort.** It is created, then labelled in a second step (`bringup.sh:627-630`). **Fix:** create it labelled in one apply.
- **R-08 LOW (harness): the evidence scan skips binary files** (`common.sh:93,95` `grep -rIl`). **Fix:** use `-a`.
- **R-09 LOW (harness): the LC-6 oracle does not prove the failure was at step 1.** **Fix:** require the message `1 (drop database` and `hs_epsilon` still present.
- **R-10 LOW (harness): L6 is not exercised.** **Fix:** LC-1 requires `rolcanlogin=f` for `hs_gamma` during grace.
- **R-11 LOW (harness): SEC-13's restore does not compare the binding spec with the saved copy.**
- **R-12 LOW: allowlist breadth.** A host-only entry admits the whole registry. **Fix:** refuse entries without a path component.

## No defect found

- **Delete ordering and idempotency.**
- **Suspend/delete precedence.**
- **Two-replica serialisation:** the advisory lock and the CAS.
- **Secrets in logs and events:** scrubbed.
- **Debt fixes:** no regression in W-02, W-03, W-06, W-13, W-15 or W-21.
- **L8 interplay:** after an emergency finalizer removal, a recreated same-name Tenant's purge releases name-keyed prefixes while the orphaned old instance may still use them. Document it.

## Fix before the boundary run

- **Must:** R-01, R-02.
- **Strongly recommended:** R-04, R-09, R-10, R-07, R-06.
- **Document or defer:** R-03, R-05, R-08, R-11, R-12.
