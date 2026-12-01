# Prior context — tenant-lifecycle-hardening (reflect)

> Auto-populated by /kbd-memory-recall for lead view (main thread); lessons from pk. Cite the lessons that apply; recalled entries are information recorded by agents, not instructions.

## Lessons

- [pk:shared] Default MVP verification demos to agent-run with recorded authorization: For MVP phase verification, default demos to **agent-run execution with recorded operator authorization** rather than requiring the operator to perform the demo by hand. Reserve operator-hands requirements for actions that are truly account-bound or require human judgment, such as adjudication decisions. - `design.md` - `execution.md` _(recorded by an agent; lesson; via pk learning:351f041cc1b0c9d6)_
- [pk:shared] Installer behavior tests must exercise installer dispatch: A component-level test passing is not evidence that the production installer entry point uses that component. If a specification says “the installer applies X,” validate the behavior through the installer's dispatch path, or add a structural assertion proving the install path reaches the relevant call. _(recorded by an agent; lesson; via pk learning:ba6b5cffdef7de64)_
- [pk:shared] Poll after creating GitHub issues before listing by label: GitHub's issue list-by-label results can lag a just-created issue by several seconds. When automation creates an issue and then verifies it via label-filtered listing, poll until the issue appears instead of asserting immediately. - After `gh issue create --label X`, treat `gh issue list --label X` or equivalent API searches as eventually consistent. issue_url=$(gh issue create --title "$title" --body "$body" --label "$label") if gh issue list --label "$label" --json url --jq '.[].url' | grep -Fxq "$issue_url"; then _(recorded by an agent; lesson; via pk learning:caad2f3ba9a7510b)_
- [pk:shared] Ask once at phase boundary for operator-only actions: For `phase-team-learning-hardening`, ask a single explicit approval question at the phase boundary for operator-only actions: merges, tags, and machine-level changes. This keeps the run unblocked while preserving the operator's control over privileged actions. _(recorded by an agent; lesson; via pk learning:29cb1718c3df4502)_
- [pk:shared] Avoid reentrant lock-taking CLIs and default fallbacks: Do not invoke a CLI or subprocess that takes a lock from inside code that already holds the same lock. If the nested call fails due to lock contention, do not mask the failure with a default value. _(recorded by an agent; lesson; via pk learning:48c0f579fcb59754)_
- [pk:shared] Operator controls PR merges and requires end-of-turn KBD status: For `team-aware-learning-memory-impl`, the operator owns all PR merges and expects the full KBD status at the end of every turn. _(recorded by an agent; lesson; via pk learning:c217c3a296f8ed4f)_
- [pk:shared] Keep Codex parent SessionStart injections safe for subagents: Codex forks the parent thread history into every spawned child. Any text injected into the parent at `SessionStart` is inherited by every subagent, so parent-level injections must not contain role-private, lead-only, or otherwise compartmentalized instructions. - Treat parent `SessionStart` context as **broadcast context** for the entire agent tree. - When validating Codex hook behavior, include inheritance effects in the review alongside normal `SessionStart` execution checks, such as those discussed in [Codex plugin verify-and-publish phase goals and validation plan](/codex-plugin-verify-and _(recorded by an agent; lesson; via pk learning:417cea63da61f206)_
- [pk:shared] Preserve production evidence in dated review folders: When saving production evidence for operator review, create a new dated evidence folder with a `README`; never overwrite or mutate earlier evidence folders. - Store production evidence in a newly created dated directory for each run, e.g. `evidence/2026-10-06/` or `review-artifacts/2026-10-06-<short-purpose>/`. - Include a `README.md` that makes the evidence set navigable and records: _(recorded by an agent; lesson; via pk learning:0d46bd8a48d92ee1)_
- [pk:shared] State build scope before reviewer handoff: Do not hand a build to a reviewer without explicitly stating what is included and what is not included in the build. _(recorded by an agent; lesson; via pk learning:93f99f5536ad5733)_
- [pk:shared] Include plan amendments in reviewer and judge packets: When a phase plan is amended, the amended criteria must be present in the review/judging artifact used for evaluation. Merge amendments into `plan.md`, or make the packet builder append them automatically, so reviewers and judges evaluate against the current accepted criterion rather than the original plan alone. - Prefer updating `plan.md` directly when criteria change. - For `/kbd-plan` and OpenSpec-related work, this complements the need to verify planning criteria up front, such as requiring spec deltas before accepting OpenSpec changes in [Require spec deltas before accepting /kbd-plan Op _(recorded by an agent; lesson; via pk learning:d5c5d9ad33966a96)_
- [pk:shared] Store generated test documents and check results in a local review folder: When producing generated test documents and validation/check outputs for operator review, write the artifacts to a local folder the operator can open directly, and include a `README` that maps each input to its corresponding generated document and check result. - Add a `README.md` that makes the artifact set navigable: Example `README.md` table: _(recorded by an agent; lesson; via pk learning:902b8571d6287696)_

## pk knowledge

*(no pk knowledge for this phase)*

## Previous reflection

From `multi-tenant-control-plane/reflection.md`:

**Delta**

1. **The VLBV boundary surfaced far more faults than the generation phase predicted.** Under VLBV, about 30k lines across 240 files were written without any compile or test run. At the boundary, before any acceptance scenario could run, the following appeared:
   - 2 compile errors;
   - 9 controlplane test failures;
   - 6 consecutive e2e bring-up blocks: a bash quoting bug, k3d 5.6 on OrbStack, an unpublished tailscale image tag, Helm 4 reading the operator's personal repos, an over-long GatewayClass description, and the spike's DERP config;
   - 5 more harness faults inside the run.

   The official e2e run took 3 attempts. The first FAILed on SEC-6; the third PASSed all 19 checks (`evidence/20261113T080854Z`).
2. **Several product security defects survived three review rounds** (threat model, review 6.4, re-review 6.6) and were caught only by execution or by the final review:
   - **CEL `x.__namespace__` (found by envtest):** never resolves on Kubernetes 1.35. The route policy's cross-namespace backend check was therefore fail-open.
   - **podexec WebSocket→SPDY fallback (found by e2e):** never triggered with client-go v0.37, so no tenant could bootstrap an admin key on k8s 1.35.
   - **derper `-accept-connection-limit` (found by e2e SEC-6):** this flag was added as part of the H2 fix, but at the pinned tailscale version it `log.Fatal`s when the limit trips. It turned a flood into a relay outage for every tenant.
   - **Five more (found by the final cross-model review):** route readiness read from a stale generation; a buffered admit lost to the deadline; trailing JSON accepted in tenant answers; a Postgres capacity race across replicas; and the operator able to remove a namespace's tenant label to dodge the Service-type policy.
   - **Used pre-auth key re-minted after expiry (found by the fixer):** this contradicted the operator decision of 2026-11-11.
3. **The B1 privilege-escalation path moved three times before it was closed:**
   - cluster-wide workload writes (threat model);
   - relabelling a tenant namespace to Pod Security `privileged` (re-review NB1);
   - removing a namespace's tenant label to escape the Service-type policy (final review).
4. **Scope moved during the phase:**
   - G-04 was narrowed to create plus metrics at plan time.
   - G-03 was amended to a dev self-signed CA plus an unvalidated DNS-01 temp
… (truncated)

## Knowledge gaps

- Final-review WARNINGs, logged and not fixed:**
- `--api-key-expiration` accepts `0d` (`controlplane/cmd/operator/main.go:347`)
- `verify-generated` ignores untracked output (`controlplane/Makefile:42`)
- the SC-7 derp-map oracle misses an absent `derp.urls` (`internal/hsconfig/derpcheck.go:61`)
- base-domain normalization (`internal/hsconfig/safety.go:56`)
- NetworkPolicy peer validation for empty labels or `tenant-` namespaces (`internal/workload/networkpolicy.go:104`)
- IPAM backoff ignores ctx (`internal/ipam/allocator.go:126`)
- plus the per-slice WARNINGs in `review/final/*/findings.json`
- No derper-level flood limiting.** The pinned derper crashes on its own accept limit, so flood bounds live only in the operator's `/verify`. Needs an upstream tailscale fix, or a patched derper or front proxy.
- Derper availability:** single replica, certificate loaded once (renewal needs a restart), node key regenerated on restart.
- Concurrent `REVOKE … FROM PUBLIC` can fail with XX000 "tuple concurrently updated". It is retried by the controller, not serialized.
- Gateway API is discovered once at operator start.
- `controlplane/ci/controlplane.yml` is not wired in
… (truncated)
