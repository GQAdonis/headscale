# Tasks: tenant-isolation-acceptance

Model assignments: see `.kbd-orchestrator/phases/multi-tenant-control-plane/plan.md` → Task model assignments, rows `multi-tenant-control-plane | tenant-isolation-acceptance | <task id>`.

## 6. End-to-end isolation harness, threat model and security review

- [x] 6.1 Write the e2e harness bring-up (k3d, cert-manager, Envoy Gateway, dev overlay, CA trust; CoreDNS records: tenant hostnames → Gateway, derp.know-me.tools → derper Service) with idempotent teardown
- [x] 6.2 Implement scenario checks SC-1..SC-11 with negative controls and JSON evidence output
- [x] 6.3 Write the tenant-isolation threat model in .agent-team/findings/security/threat-model.md (RBAC incl. cluster-wide pods/exec, Secrets, NetworkPolicy, derper verify, Postgres roles, API key lifetime)
- [x] 6.4 Security review of the complete implementation; record findings with severity in .agent-team/findings/security/
- [x] 6.5 Remediate every blocking security finding in the owning change's code and record the fix evidence against the finding ID
- [x] 6.6 Independent re-review of the remediations; tenant-isolation-acceptance is complete only when no blocking finding is open, and docs start only after that
