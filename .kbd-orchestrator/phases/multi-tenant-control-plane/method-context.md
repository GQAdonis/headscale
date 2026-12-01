# Derived method context

Method: VLBV; phase: multi-tenant-control-plane; revision: 207; status: BLOCKED.

This is a recovery index, not execution permission. Resolve current canonical decisions and contract before dependent action.

```json
{
  "schemaVersion": 1,
  "kind": "kbd.derived-method-context",
  "generatedAt": "2026-11-13T13:41:03.735Z",
  "authority": "derived-read-only-index; canonical signed decisions, phase binding, contract and governing host policy remain authority",
  "projectId": "8bc7ec73-97a7-4fc0-b3d4-70246917c462",
  "runId": "multi-tenant-control-plane-20261109T230627Z",
  "phaseId": "multi-tenant-control-plane",
  "sourceRevision": 207,
  "phaseDirectory": ".kbd-orchestrator/phases/multi-tenant-control-plane",
  "contract": {
    "path": ".kbd-orchestrator/phases/multi-tenant-control-plane/adopted-contract.json",
    "observation": "observed",
    "sha256": "a9eb06417f487845fc82dec4c2c87aacf044c0100917a2d35c55bb1316e5e08e",
    "contractDigest": "42a0762c5d1e77155e229f3ab26ff33c31f5b76fa77b3091c2df4ca50dc5d32e",
    "binding": {
      "contractPath": ".kbd-orchestrator/phases/multi-tenant-control-plane/adopted-contract.json",
      "contractDigest": "42a0762c5d1e77155e229f3ab26ff33c31f5b76fa77b3091c2df4ca50dc5d32e",
      "scenarioDigests": {
        "SC-1": "0b90d86c535aadf6f11e74135e59c2fd21b17eaf1a00042890fee687bbe4ceab",
        "SC-10": "983888ceffd4e18f86e726bd8371b1274a5713dee4000b27e0a0c90389f83d5c",
        "SC-11": "9afcf401f9e46b19ce09f9675d95a78e2cfd20ef2c7b9f569d2efc2c84d421f3",
        "SC-2": "eba55d22a94e4011e99ce06a4b1154d930346994ede7e4de5e7184c7f672538b",
        "SC-3": "13352645cbb98d57ed8cf339abc527a8cafde13ccab81c3031f70cb613b1eccd",
        "SC-4": "5fb80ffe5ff1525dad3ee690cc6b7428128e6316734d7755d0b2155d33160036",
        "SC-5": "c50ae8ee0f0199fdf8dba6821023683a45d70e7e57227a2cdb8725b909017ac8",
        "SC-6": "07c0f3ca295a26d5e042d4b96606eb29fdbefd59e400218d78939550cd9a7633",
        "SC-7": "f50489e687319ac306a6e57fa13acb2f9adf05e861ef8fbb6b357d181b8a4cfa",
        "SC-8": "6b4a0fe9d86d643d5160e1645d84e9a25469a0158e9d687867ec611badc21b99",
        "SC-9": "9cf745c971c95fb7790a2bd1bbe36b093b4c47754b09f8944757bdcb90b01ba1",
        "SEC-1": "0c8a6168a49561afbd60fb709fd53eec84818bd5e2a6af5eb52c30b7a9dd2d48",
        "SEC-2": "a6a1d176bf0baf86a08f3345a168ff076e97914e0297f1d13a2daab281fe5d20",
        "SEC-3": "eee127055ab9488b819addd24ff5d7448cefd821347609cfc639bac22e2c8f53",
        "SEC-4": "8e2a42cd12a1befac207b2fb6d32a281a524442490bd7f601cca400ec505da27",
        "SEC-5": "3249fc3b92e32474c19cc4110025168fcf9a73ccd3ecb31902b2dacb2da8a383",
        "SEC-6": "a670369f0597d78727ddf6cb097afb7cd569ffff0d1f5b9f5708d107191b2f06",
        "SEC-7": "93729df8fafdec47be09e2e914eacd749aeef5e1dc82ddf7939fe255ded513af",
        "SEC-8": "cf4d14a2bb3d590ff81949f1ad896c7501a69220c03d2fdca0c99c7ffbb85284"
      },
      "planRevision": 1,
      "adoptionDecisionId": "contract-adoption-multi-tenant-control-plane-42a0762c",
      "bindingRevision": 4,
      "amendedScenarios": [
        "SEC-2"
      ],
      "authority": {
        "manifestRaw": "{\"action\":\"amend-contract\",\"approver\":\"travis@tribehealthsolutions.com\",\"contractPath\":\".kbd-orchestrator/phases/multi-tenant-control-plane/adopted-contract.json\",\"kind\":\"kbd.scope-authority\",\"namespace\":\"prometheus-kbd-scope-amendment\",\"newContractDigest\":\"42a0762c5d1e77155e229f3ab26ff33c31f5b76fa77b3091c2df4ca50dc5d32e\",\"nonce\":\"4f019c1695d917d05338bc4cd91d9f8d\",\"phaseId\":\"multi-tenant-control-plane\",\"previousContractDigest\":\"2d31e4029232ef96aa0014ad2476efa0d898c05e99bf4eff23ed645010b7734a\",\"projectId\":\"8bc7ec73-97a7-4fc0-b3d4-70246917c462\",\"reason\":\"SEC-2 namespace-patch oracle judged by admission dry-run refusal, can-i recorded; operator-approved 2026-11-12\",\"runId\":\"multi-tenant-control-plane-20261109T230627Z\",\"scenarioChanges\":{\"added\":[],\"modified\":[\"SEC-2\"],\"removed\":[]},\"schemaVersion\":\"1\",\"timestamp\":\"2026-11-12T12:35:48Z\"}",
        "manifestSha256": "b8eb131c325cd451e7b777da6f60e414e33d87961b9afd482561387eaddc6607",
        "signature": "-----BEGIN SSH SIGNATURE-----\nU1NIU0lHAAAAAQAAADMAAAALc3NoLWVkMjU1MTkAAAAgsgqOvzJMpDfEY0CKRyfxixLl97\nUxT+bg/r6Jl4BBHFcAAAAecHJvbWV0aGV1cy1rYmQtc2NvcGUtYW1lbmRtZW50AAAAAAAA\nAAZzaGE1MTIAAABTAAAAC3NzaC1lZDI1NTE5AAAAQHUGxvjpd7WB32gTvLC0Jtigu6TZzL\n4e6/kpGxEDdpc9EHd0hxSif7q/761dE+JLLc0SAPYtktgTFa2YcL1jlQ8=\n-----END SSH SIGNATURE-----\n",
        "approver": "travis@tribehealthsolutions.com",
        "namespace": "prometheus-kbd-scope-amendment",
        "allowedSignersSha256": "4c32adefb70e281e6c78f3ecb562088ef82209c54a9a01b1ed630ba3ed78a573"
      }
    },
    "identity": {
      "projectId": "8bc7ec73-97a7-4fc0-b3d4-70246917c462",
      "runId": "multi-tenant-control-plane-20261109T230627Z",
      "phaseId": "multi-tenant-control-plane",
      "planRevision": 1,
      "contractDigest": "42a0762c5d1e77155e229f3ab26ff33c31f5b76fa77b3091c2df4ca50dc5d32e"
    }
  },
  "selectedMethod": "VLBV",
  "methodDecision": {
    "id": "method-vlbv-multi-tenant-control-plane-5",
    "summary": "KBD-METHOD {\"phaseId\":\"multi-tenant-control-plane\",\"contractDigest\":\"42a0762c5d1e77155e229f3ab26ff33c31f5b76fa77b3091c2df4ca50dc5d32e\",\"method\":\"VLBV\",\"retiredMethods\":[],\"references\":[{\"path\":\".kbd-orchestrator/phases/multi-tenant-control-plane/adopted-contract.json\",\"sha256\":\"a9eb06417f487845fc82dec4c2c87aacf044c0100917a2d35c55bb1316e5e08e\"},{\"path\":\"openspec/changes/add-tenant-operator-foundation/specs/tenant-model/spec.md\",\"sha256\":\"0712aada195c2955291b1706475ec8158d133eaeedf318fc138ea76da71d1009\"},{\"path\":\"openspec/changes/multi-tenancy-operator-docs/specs/operator-docs/spec.md\",\"sha256\":\"2433d7e2beadc12e9fbe479363d4d00237116ced90ef9fa05e45a1e5feb4c92e\"},{\"path\":\"openspec/changes/provision-tenant-database/specs/tenant-database/spec.md\",\"sha256\":\"2eb4fe462afc782f5c567211324c21472a0b98831426355cff30ed1f62d03b62\"},{\"path\":\"openspec/changes/provision-tenant-headscale-instance/specs/tenant-instance/spec.md\",\"sha256\":\"f11b04e1a80851cbb3709c2e98d3ab048432c71d2bf460651ccfe8e4fce00c39\"},{\"path\":\"openspec/changes/route-tenant-hostnames/specs/tenant-routing/spec.md\",\"sha256\":\"6467fd991701ab478c5f5d9dc41c546f4c19036fe04dda22dd194eee02759a82\"},{\"path\":\"openspec/changes/shared-derp-verify-fanout/specs/shared-derp/spec.md\",\"sha256\":\"5e8247624190b26a97b1c425ef37a8a7dec4cb8a05138558bb88bc692e11a760\"},{\"path\":\"openspec/changes/tenant-isolation-acceptance/specs/tenant-isolation-acceptance/spec.md\",\"sha256\":\"f78ecd73d2f0da0c43bf78f863e15a87794818e6e4d518cbd5c59ecf81901fc3\"}],\"note\":\"Re-pinned after tenant-instance spec amendment recording the operator pre-auth key decision (final review item 1); method and contract unchanged\"}",
    "planRevision": 1,
    "supersedes": "method-vlbv-multi-tenant-control-plane-4"
  },
  "retiredMethods": [],
  "references": [
    {
      "path": ".kbd-orchestrator/phases/multi-tenant-control-plane/adopted-contract.json",
      "observation": "observed",
      "sha256": "a9eb06417f487845fc82dec4c2c87aacf044c0100917a2d35c55bb1316e5e08e",
      "expectedSha256": "a9eb06417f487845fc82dec4c2c87aacf044c0100917a2d35c55bb1316e5e08e",
      "matches": true
    },
    {
      "path": "openspec/changes/add-tenant-operator-foundation/specs/tenant-model/spec.md",
      "observation": "missing",
      "sha256": null,
      "expectedSha256": "0712aada195c2955291b1706475ec8158d133eaeedf318fc138ea76da71d1009",
      "matches": false
    },
    {
      "path": "openspec/changes/multi-tenancy-operator-docs/specs/operator-docs/spec.md",
      "observation": "missing",
      "sha256": null,
      "expectedSha256": "2433d7e2beadc12e9fbe479363d4d00237116ced90ef9fa05e45a1e5feb4c92e",
      "matches": false
    },
    {
      "path": "openspec/changes/provision-tenant-database/specs/tenant-database/spec.md",
      "observation": "missing",
      "sha256": null,
      "expectedSha256": "2eb4fe462afc782f5c567211324c21472a0b98831426355cff30ed1f62d03b62",
      "matches": false
    },
    {
      "path": "openspec/changes/provision-tenant-headscale-instance/specs/tenant-instance/spec.md",
      "observation": "missing",
      "sha256": null,
      "expectedSha256": "f11b04e1a80851cbb3709c2e98d3ab048432c71d2bf460651ccfe8e4fce00c39",
      "matches": false
    },
    {
      "path": "openspec/changes/route-tenant-hostnames/specs/tenant-routing/spec.md",
      "observation": "missing",
      "sha256": null,
      "expectedSha256": "6467fd991701ab478c5f5d9dc41c546f4c19036fe04dda22dd194eee02759a82",
      "matches": false
    },
    {
      "path": "openspec/changes/shared-derp-verify-fanout/specs/shared-derp/spec.md",
      "observation": "missing",
      "sha256": null,
      "expectedSha256": "5e8247624190b26a97b1c425ef37a8a7dec4cb8a05138558bb88bc692e11a760",
      "matches": false
    },
    {
      "path": "openspec/changes/tenant-isolation-acceptance/specs/tenant-isolation-acceptance/spec.md",
      "observation": "missing",
      "sha256": null,
      "expectedSha256": "f78ecd73d2f0da0c43bf78f863e15a87794818e6e4d518cbd5c59ecf81901fc3",
      "matches": false
    }
  ],
  "includedValue": [
    "add-tenant-operator-foundation: Tenant CRD, operator skeleton, prefix allocator and module guardrails",
    "provision-tenant-database: Per-tenant Postgres database and role on the operator-supplied server",
    "provision-tenant-headscale-instance: Render, run and bootstrap one headscale instance per tenant",
    "route-tenant-hostnames: Gateway API routing of <tenant>.know-me.tools including /ts2021",
    "shared-derp-verify-fanout: Shared derper with control-plane /verify fan-out",
    "tenant-isolation-acceptance: End-to-end isolation harness, threat model and security review",
    "multi-tenancy-operator-docs: Operator documentation in docs/multi-tenancy/"
  ],
  "exclusions": [
    "Tenant upgrade, backup/restore, suspend, delete",
    "Tenant self-service API; tenant-scoped authorization",
    "SQLite tenants; non-Kubernetes runtimes",
    "Billing/quotas; per-tenant OIDC beyond config pass-through",
    "Upstreaming; validated production DNS-01 issuance (template only, G-03 amended)"
  ],
  "stage": "reflect",
  "stageAuthority": {
    "operations": [
      "discover/define/plan within governing policy"
    ],
    "implementationComplete": true,
    "verificationAuthority": "separately authorized whole-value-phase boundary required; this index grants none",
    "executableTestAuthoring": "governed by host policy; where that policy is production-first, defer until the complete agreed production work"
  },
  "governingInstructions": [
    {
      "path": "AGENTS.md",
      "observation": "observed",
      "sha256": "38f13c731fe38dd9e596533acd6b00b566e0ac28f622d42456bbae33284b9aed"
    },
    {
      "path": "CLAUDE.md",
      "observation": "observed",
      "sha256": "fdd4169adc924912fa49a333caf5b08a9d605f9b09f8991dd1afc0b05cb6181a"
    },
    {
      "path": ".kbd-orchestrator/constraints.md",
      "observation": "observed",
      "sha256": "d01ac92a2ee415605e0df5bb038aae085aa6ebbbe3a0490441ae113dc2c08796"
    }
  ],
  "policyConflicts": [],
  "candidateAndEvidence": {
    "freshness": "Keyed on contract digest, plan revision, per-change spec digest, git tree hash of controlplane/ and deploy/ (operator image digest), headscale/tailscale-client/derper image digests, Envoy Gateway, cert-manager and k3d versions; the full boundary packet re-runs after task 6.5 and after any later implementation or image change; a key change invalidates only dependent scenario evidence; history preserved",
    "paths": [
      "evidence/e2e.json",
      "per-command exit codes in execution.md",
      "image digests"
    ]
  },
  "budgets": {
    "adopted": {
      "timeMinutes": 900,
      "toolCalls": 2500,
      "repairAttempts": 3,
      "noProgressLimit": 3,
      "tokenBudget": "UNKNOWN",
      "tokenFallback": "toolCalls ceiling governs",
      "exhaustion": "checkpoint + BLOCKED; never silent PASS; docs/state may be saved without running product tests"
    },
    "consumption": {
      "noProgress": 0,
      "repairAttempts": 1,
      "timeMinutes": 510,
      "toolCalls": 2150
    }
  },
  "unresolved": {
    "boundaryObligations": {},
    "blockers": [],
    "instruction": "Unknown side effects require reconciliation before retry, not a fresh attempt assumption."
  },
  "preserve": [
    "latest non-superseded method decision and retiredMethods; old commands/memory are context only",
    "original contract snapshots, evidence and source/build/configuration/fixture/assertion identity",
    "all budget consumption/high-water marks, including UNKNOWN prior usage; never reset on recovery",
    "unresolved effects and cleanup/receipt obligations; reconcile uncertain effects before retry"
  ],
  "hostCapabilities": {
    "platform": "darwin",
    "nodeVersion": "v24.11.1",
    "observedInterfaces": [
      "canonical status",
      "typed phase disposition",
      "project-owned file identity"
    ],
    "executionInterception": "not provided by this helper",
    "commandInventoryIsPermission": false
  },
  "control": {
    "mode": "instruction-only",
    "observed": [
      "canonical references and file identities"
    ],
    "enforced": [
      "only named existing signed runtime mutations; no generic shell/tool interception claimed"
    ],
    "unsupported": [
      "universal model obedience or arbitrary tool interception"
    ]
  },
  "status": "BLOCKED",
  "blockers": [
    "selected method reference changed or missing: openspec/changes/add-tenant-operator-foundation/specs/tenant-model/spec.md",
    "selected method reference changed or missing: openspec/changes/multi-tenancy-operator-docs/specs/operator-docs/spec.md",
    "selected method reference changed or missing: openspec/changes/provision-tenant-database/specs/tenant-database/spec.md",
    "selected method reference changed or missing: openspec/changes/provision-tenant-headscale-instance/specs/tenant-instance/spec.md",
    "selected method reference changed or missing: openspec/changes/route-tenant-hostnames/specs/tenant-routing/spec.md",
    "selected method reference changed or missing: openspec/changes/shared-derp-verify-fanout/specs/shared-derp/spec.md",
    "selected method reference changed or missing: openspec/changes/tenant-isolation-acceptance/specs/tenant-isolation-acceptance/spec.md"
  ]
}
```
