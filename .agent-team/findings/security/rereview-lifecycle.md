# Security re-review: lifecycle remediation (task 6.4 confirmation)

- **Author:** security-reviewer (claude-opus-5-5, separate context), 2026-11-14. Read-only; saved by the lead.
- **Scope:** commit `c3b08909`.
- **Not confirmed:** the Postgres behaviour behind RR-01 and RR-02 was not checked against a running server.

## Verdicts

| ID | Verdict |
|---|---|
| R-01 | CLOSED. Only `hs_<t>` is considered. Tenants are NOCREATEDB/NOCREATEROLE, so a tenant cannot redirect the drop. |
| R-02 | CLOSED for (b). (a) is CLOSED for a single tenant; see RR-02 for the colluding case. **No regression in Ensure:** its statements do not resolve names through `public`. New vector: RR-01. |
| R-03 | CLOSED. Overlays do not touch the policy; the expressions match. **Residual LOW:** the rule check accepts a rule whose `apiGroups`, `resourceNames` or `scope` exclude core namespaces. |
| R-04 | CLOSED |
| R-05a | CLOSED; wedge residual RR-05 |
| R-05b | CLOSED; stale docs RR-04 |
| R-06 | CLOSED |
| R-07 | CLOSED |
| R-08 | CLOSED |
| R-09 | CLOSED |
| R-10 | CLOSED |
| R-11 | CLOSED |
| R-12 | CLOSED |

## New findings

- **RR-01 MEDIUM: a peer tenant sets `role` on its own database and wedges another tenant's role drop.**
  - **Path:** `ALTER DATABASE hs_bravo SET role = 'hs_bravo'` makes the admin's `dropOwnedIn` session run as `hs_bravo`, so `DROP OWNED` is denied.
  - **Fix:**
    1. `SET ROLE NONE` before `DROP OWNED`.
    2. Assert `current_user = session_user`.
    3. Optionally pin `role=none` at startup.
    4. Add a SEC-11b `role` sub-case.
- **RR-02 LOW: R-02(a) is reachable with a colluding tenant** (a CONNECT grant plus racing ALTER). Accept and document; PurgeFailed names the database.
- **RR-03 LOW: a failed ALLOW_CONNECTIONS restore leaves the database open**, while the event says it was closed again. **Fix:** report restore success per database and word the event from it; document the manual fix.
- **RR-04 LOW (docs):** the troubleshooting text is stale (the skew is now 5 min; new step-3 message; the guard now fails at step 1 with new refusals). `install.md` lacks the R-12 path rule.
- **RR-05 LOW: wedge on resume after quarantine expiry**, if step 4 fails for longer than the quarantine. **Fix:** a status marker, or document that emergency finalizer removal is safe after release.
- **RR-06 LOW (harness): SEC-11b does not assert the operator's own restore, or that the tamper landed before the purge.**

## Does anything block the boundary run?

No BLOCKING or HIGH finding. RR-01 is recommended before the run; RR-06 and RR-04 are cheap.
