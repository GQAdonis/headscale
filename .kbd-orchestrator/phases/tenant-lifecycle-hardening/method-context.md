# Derived method context

Method: VLBV; phase: tenant-lifecycle-hardening; revision: 333; status: RESOLVED_REFERENCES.

This is a recovery index, not execution permission. Resolve current canonical decisions and contract before dependent action.

```json
{
  "schemaVersion": 1,
  "kind": "kbd.derived-method-context",
  "generatedAt": "2026-11-14T15:11:48.063Z",
  "authority": "derived-read-only-index; canonical signed decisions, phase binding, contract and governing host policy remain authority",
  "projectId": "8bc7ec73-97a7-4fc0-b3d4-70246917c462",
  "runId": "multi-tenant-control-plane-20261109T230627Z",
  "phaseId": "tenant-lifecycle-hardening",
  "sourceRevision": 333,
  "phaseDirectory": ".kbd-orchestrator/phases/tenant-lifecycle-hardening",
  "contract": {
    "path": ".kbd-orchestrator/phases/tenant-lifecycle-hardening/adopted-contract.json",
    "observation": "observed",
    "sha256": "68da48d2fed1fe9aa5eb22b36e9bd2da158c88ac5a2094a4a865c77094df3a8e",
    "contractDigest": "b35d8c82dfd562fd687479affa5f4789acc324dceca00a2aa2d36e6f67dc37f3",
    "binding": {
      "contractPath": ".kbd-orchestrator/phases/tenant-lifecycle-hardening/adopted-contract.json",
      "contractDigest": "b35d8c82dfd562fd687479affa5f4789acc324dceca00a2aa2d36e6f67dc37f3",
      "scenarioDigests": {
        "DB-1": "2966dc497853b97335a005c6625986d3906f5f2cc4dbadd32b2b2851e173f1e5",
        "DB-2": "ef6b10ed9f8bd20df28d82a10a43e7342d813cad5f09ce7e914c4025d9dc3c3a",
        "DB-3": "7f41b90ce1d3b60a437f71ed1c63835fafd157dee64d5d7034ec1e95996b90dc",
        "LC-1": "2ce2e34f09b86c0870887a38054950e63d1a2091bebca6b8df3db9b95d9a64a6",
        "LC-2": "185ca2c318299cf133d72f969db0646eaa4f23fd077afc59459879027f617fa1",
        "LC-3": "7771ccf038e48de90995531c39fd5957acc9311c5a4bbbf035ec5f41f1c1b91a",
        "LC-4": "eafaff7a546200207ba61908982111f4cd88053ead1c7d75c74993f8c65427c7",
        "LC-5": "87e8d468e166c728b4e70c822d10ee53aca621c15b57296b1aae34b0b6ffbf1b",
        "LC-6": "d821d1b454f75af227b18ccf558ed5cf1d829964d90824fd627ca21e125030bc",
        "LC-7": "5f299a2cd0f18f15a636d1cee5784e1bc96a4c1ebb47e481eb5c443098c1e093",
        "LC-8": "afc5d6181cd7ea6b7bf2824cf39da595fd51285f0af0dc2cee3bea80b87a6202",
        "LC-9": "eb473d84df33b5a8289b60e1983a117be4cc2a3c665564bd4d2af25599a83e2c",
        "REG-1": "0f122caa07d97ebf6a6503d61a076fcd8bbf44507126320ada6392f03eb143e6",
        "SEC-10": "7164be573805252434f5407ac6c334c5cec1630b23c31b7bb164b25ef56b0ec4",
        "SEC-11": "e3e563cc26206c867b966cc2e768457b796a633f847c6bea82cf00d697442cb2",
        "SEC-12": "1fba61228fb99c865f63b33d4cbe8be5de02b343bc74e4dab742e41cda460aac",
        "SEC-13": "fe0366dddf1e02a9963564c557e51c9f388b85c58e43f4798a485fa603a68501",
        "SEC-14": "c34eaae799d6a6c834ddb9a8c8754352b97fbd311de34d74230505e067064950",
        "SEC-15": "f509445f2a094fcf71ba93602ddf8ebf7910355daa8325b8b09fae59ad70dbce",
        "SEC-9": "3ed8c17238f4346e3bd2c413e4462cb3e9074985322bc155482f3178bce721d6"
      },
      "planRevision": 1,
      "adoptionDecisionId": "contract-adoption-tenant-lifecycle-hardening-b35d8c82",
      "bindingRevision": 2,
      "amendedScenarios": [
        "LC-1",
        "LC-6",
        "LC-8",
        "LC-9",
        "SEC-10",
        "SEC-11",
        "SEC-12",
        "SEC-13",
        "SEC-14",
        "SEC-15",
        "SEC-9"
      ],
      "authority": {
        "manifestRaw": "{\"action\":\"amend-contract\",\"approver\":\"travis@tribehealthsolutions.com\",\"contractPath\":\".kbd-orchestrator/phases/tenant-lifecycle-hardening/adopted-contract.json\",\"kind\":\"kbd.scope-authority\",\"namespace\":\"prometheus-kbd-scope-amendment\",\"newContractDigest\":\"b35d8c82dfd562fd687479affa5f4789acc324dceca00a2aa2d36e6f67dc37f3\",\"nonce\":\"feda9eebcee3e5da172d385b3d36fad8\",\"phaseId\":\"tenant-lifecycle-hardening\",\"previousContractDigest\":\"2145fc423304b5d3a9c321c8cae88f1e8e120c1fe57baf367caa073c96995d4a\",\"projectId\":\"8bc7ec73-97a7-4fc0-b3d4-70246917c462\",\"reason\":\"Add threat-model and security-review scenarios LC-8, LC-9, SEC-10..SEC-15 and strengthen LC-1, LC-6, SEC-9 oracles (threat-model section 8, review-lifecycle.md, rereview-lifecycle.md)\",\"runId\":\"multi-tenant-control-plane-20261109T230627Z\",\"scenarioChanges\":{\"added\":[\"LC-8\",\"LC-9\",\"SEC-10\",\"SEC-11\",\"SEC-12\",\"SEC-13\",\"SEC-14\",\"SEC-15\"],\"modified\":[\"LC-1\",\"LC-6\",\"SEC-9\"],\"removed\":[]},\"schemaVersion\":\"1\",\"timestamp\":\"2026-11-14T13:30:47Z\"}",
        "manifestSha256": "ec3b6228162db126932e8affc664cfedb501d4c7ba5bfaa21fb80ce4344009e3",
        "signature": "-----BEGIN SSH SIGNATURE-----\nU1NIU0lHAAAAAQAAADMAAAALc3NoLWVkMjU1MTkAAAAgsgqOvzJMpDfEY0CKRyfxixLl97\nUxT+bg/r6Jl4BBHFcAAAAecHJvbWV0aGV1cy1rYmQtc2NvcGUtYW1lbmRtZW50AAAAAAAA\nAAZzaGE1MTIAAABTAAAAC3NzaC1lZDI1NTE5AAAAQGUauIdTi6IpZ6j1UrZFIfGycDryiC\nJsNWm72/sNup6FZpYxiLASiBgVf6pfEBKwnKJLHT3/q6+S7L1q/8OMrAk=\n-----END SSH SIGNATURE-----\n",
        "approver": "travis@tribehealthsolutions.com",
        "namespace": "prometheus-kbd-scope-amendment",
        "allowedSignersSha256": "4c32adefb70e281e6c78f3ecb562088ef82209c54a9a01b1ed630ba3ed78a573"
      }
    },
    "identity": {
      "projectId": "8bc7ec73-97a7-4fc0-b3d4-70246917c462",
      "runId": "multi-tenant-control-plane-20261109T230627Z",
      "phaseId": "tenant-lifecycle-hardening",
      "planRevision": 1,
      "contractDigest": "b35d8c82dfd562fd687479affa5f4789acc324dceca00a2aa2d36e6f67dc37f3"
    }
  },
  "selectedMethod": "VLBV",
  "methodDecision": {
    "id": "method-vlbv-tenant-lifecycle-hardening-2",
    "summary": "KBD-METHOD {\"phaseId\":\"tenant-lifecycle-hardening\",\"contractDigest\":\"b35d8c82dfd562fd687479affa5f4789acc324dceca00a2aa2d36e6f67dc37f3\",\"method\":\"VLBV\",\"retiredMethods\":[],\"references\":[{\"path\":\".kbd-orchestrator/phases/tenant-lifecycle-hardening/adopted-contract.json\",\"sha256\":\"68da48d2fed1fe9aa5eb22b36e9bd2da158c88ac5a2094a4a865c77094df3a8e\"},{\"path\":\"openspec/changes/extend-tenant-lifecycle-api/specs/tenant-model/spec.md\",\"sha256\":\"9fd549f0f8f6f108db0a5f030a25d8f6dcaf7f265d2f3301e460929333afffe4\"},{\"path\":\"openspec/changes/harden-operator-correctness/specs/shared-derp/spec.md\",\"sha256\":\"d93f1be977c3a198edffdadb40d984a640854bef97db190aef5f1ce2cc2e3b7e\"},{\"path\":\"openspec/changes/harden-operator-correctness/specs/tenant-database/spec.md\",\"sha256\":\"1f532bc2fc5383705a1cfa6573859922477ad382d61e800791ce4e48d72d91a9\"},{\"path\":\"openspec/changes/harden-operator-correctness/specs/tenant-instance/spec.md\",\"sha256\":\"caf93d840005c9c2f17e93ae56b804bbd85cf2ceb5b03a2ae1fe1d215be52c5a\"},{\"path\":\"openspec/changes/harden-operator-correctness/specs/tenant-routing/spec.md\",\"sha256\":\"9d737a03a83c2b94cf3c9211dda189b8b0c727b7215f55692679d820489ed8a8\"},{\"path\":\"openspec/changes/lifecycle-acceptance/specs/tenant-isolation-acceptance/spec.md\",\"sha256\":\"7fac293d535306bbb3497c10514c69c3a096329626dca1b22d662ec9deb16172\"},{\"path\":\"openspec/changes/lifecycle-operator-docs/specs/operator-docs/spec.md\",\"sha256\":\"963ed642c3d3b8dc19b9cde585436f576a228c905acbcc53d318313b1ac2089f\"},{\"path\":\"openspec/changes/per-tenant-headscale-version/specs/tenant-instance/spec.md\",\"sha256\":\"7d8ab15513169911eedb61e604078c285688fb6c267a3e5645d5262396447981\"},{\"path\":\"openspec/changes/release-tenant-resources/specs/shared-derp/spec.md\",\"sha256\":\"3d81fbbf1a6583edf629517033d8ed19fa133fc5a15bf2483b011c6807e28cea\"},{\"path\":\"openspec/changes/release-tenant-resources/specs/tenant-database/spec.md\",\"sha256\":\"c0a6059fcf2eb3e6fda67c513920fee218ff521698eda2c1c6914cadb5bac4c3\"},{\"path\":\"openspec/changes/release-tenant-resources/specs/tenant-model/spec.md\",\"sha256\":\"d21a2db613b9fbf8c3d0ed980b3efa33d0f12776d8f09d927bcb5016a167e5a3\"},{\"path\":\"openspec/changes/release-tenant-resources/specs/tenant-routing/spec.md\",\"sha256\":\"295a1b3f1d7903e4bbbc39d3778abe9d12adfde29c874f80969616536bd9f7ec\"},{\"path\":\"openspec/changes/tenant-suspend-resume/specs/tenant-instance/spec.md\",\"sha256\":\"a84691138960ea3754e826501dc6a30356e74ffea49072d23d8ab177f2e211de\"}],\"note\":\"Re-pinned after signed contract amendment 1 (LC-8, LC-9, SEC-10..SEC-15) and the L5 grace-clock spec amendment; method unchanged\"}",
    "planRevision": 1,
    "supersedes": "method-vlbv-tenant-lifecycle-hardening-1"
  },
  "retiredMethods": [],
  "references": [
    {
      "path": ".kbd-orchestrator/phases/tenant-lifecycle-hardening/adopted-contract.json",
      "observation": "observed",
      "sha256": "68da48d2fed1fe9aa5eb22b36e9bd2da158c88ac5a2094a4a865c77094df3a8e",
      "expectedSha256": "68da48d2fed1fe9aa5eb22b36e9bd2da158c88ac5a2094a4a865c77094df3a8e",
      "matches": true
    },
    {
      "path": "openspec/changes/extend-tenant-lifecycle-api/specs/tenant-model/spec.md",
      "observation": "observed",
      "sha256": "9fd549f0f8f6f108db0a5f030a25d8f6dcaf7f265d2f3301e460929333afffe4",
      "expectedSha256": "9fd549f0f8f6f108db0a5f030a25d8f6dcaf7f265d2f3301e460929333afffe4",
      "matches": true
    },
    {
      "path": "openspec/changes/harden-operator-correctness/specs/shared-derp/spec.md",
      "observation": "observed",
      "sha256": "d93f1be977c3a198edffdadb40d984a640854bef97db190aef5f1ce2cc2e3b7e",
      "expectedSha256": "d93f1be977c3a198edffdadb40d984a640854bef97db190aef5f1ce2cc2e3b7e",
      "matches": true
    },
    {
      "path": "openspec/changes/harden-operator-correctness/specs/tenant-database/spec.md",
      "observation": "observed",
      "sha256": "1f532bc2fc5383705a1cfa6573859922477ad382d61e800791ce4e48d72d91a9",
      "expectedSha256": "1f532bc2fc5383705a1cfa6573859922477ad382d61e800791ce4e48d72d91a9",
      "matches": true
    },
    {
      "path": "openspec/changes/harden-operator-correctness/specs/tenant-instance/spec.md",
      "observation": "observed",
      "sha256": "caf93d840005c9c2f17e93ae56b804bbd85cf2ceb5b03a2ae1fe1d215be52c5a",
      "expectedSha256": "caf93d840005c9c2f17e93ae56b804bbd85cf2ceb5b03a2ae1fe1d215be52c5a",
      "matches": true
    },
    {
      "path": "openspec/changes/harden-operator-correctness/specs/tenant-routing/spec.md",
      "observation": "observed",
      "sha256": "9d737a03a83c2b94cf3c9211dda189b8b0c727b7215f55692679d820489ed8a8",
      "expectedSha256": "9d737a03a83c2b94cf3c9211dda189b8b0c727b7215f55692679d820489ed8a8",
      "matches": true
    },
    {
      "path": "openspec/changes/lifecycle-acceptance/specs/tenant-isolation-acceptance/spec.md",
      "observation": "observed",
      "sha256": "7fac293d535306bbb3497c10514c69c3a096329626dca1b22d662ec9deb16172",
      "expectedSha256": "7fac293d535306bbb3497c10514c69c3a096329626dca1b22d662ec9deb16172",
      "matches": true
    },
    {
      "path": "openspec/changes/lifecycle-operator-docs/specs/operator-docs/spec.md",
      "observation": "observed",
      "sha256": "963ed642c3d3b8dc19b9cde585436f576a228c905acbcc53d318313b1ac2089f",
      "expectedSha256": "963ed642c3d3b8dc19b9cde585436f576a228c905acbcc53d318313b1ac2089f",
      "matches": true
    },
    {
      "path": "openspec/changes/per-tenant-headscale-version/specs/tenant-instance/spec.md",
      "observation": "observed",
      "sha256": "7d8ab15513169911eedb61e604078c285688fb6c267a3e5645d5262396447981",
      "expectedSha256": "7d8ab15513169911eedb61e604078c285688fb6c267a3e5645d5262396447981",
      "matches": true
    },
    {
      "path": "openspec/changes/release-tenant-resources/specs/shared-derp/spec.md",
      "observation": "observed",
      "sha256": "3d81fbbf1a6583edf629517033d8ed19fa133fc5a15bf2483b011c6807e28cea",
      "expectedSha256": "3d81fbbf1a6583edf629517033d8ed19fa133fc5a15bf2483b011c6807e28cea",
      "matches": true
    },
    {
      "path": "openspec/changes/release-tenant-resources/specs/tenant-database/spec.md",
      "observation": "observed",
      "sha256": "c0a6059fcf2eb3e6fda67c513920fee218ff521698eda2c1c6914cadb5bac4c3",
      "expectedSha256": "c0a6059fcf2eb3e6fda67c513920fee218ff521698eda2c1c6914cadb5bac4c3",
      "matches": true
    },
    {
      "path": "openspec/changes/release-tenant-resources/specs/tenant-model/spec.md",
      "observation": "observed",
      "sha256": "d21a2db613b9fbf8c3d0ed980b3efa33d0f12776d8f09d927bcb5016a167e5a3",
      "expectedSha256": "d21a2db613b9fbf8c3d0ed980b3efa33d0f12776d8f09d927bcb5016a167e5a3",
      "matches": true
    },
    {
      "path": "openspec/changes/release-tenant-resources/specs/tenant-routing/spec.md",
      "observation": "observed",
      "sha256": "295a1b3f1d7903e4bbbc39d3778abe9d12adfde29c874f80969616536bd9f7ec",
      "expectedSha256": "295a1b3f1d7903e4bbbc39d3778abe9d12adfde29c874f80969616536bd9f7ec",
      "matches": true
    },
    {
      "path": "openspec/changes/tenant-suspend-resume/specs/tenant-instance/spec.md",
      "observation": "observed",
      "sha256": "a84691138960ea3754e826501dc6a30356e74ffea49072d23d8ab177f2e211de",
      "expectedSha256": "a84691138960ea3754e826501dc6a30356e74ffea49072d23d8ab177f2e211de",
      "matches": true
    }
  ],
  "includedValue": [
    "harden-operator-correctness: 21 final-review WARNINGs, REVOKE contention, late Gateway API discovery, CI workflow, tooling",
    "extend-tenant-lifecycle-api: spec.suspend, spec.headscaleImage, lifecycle status, --deletion-grace-period, --prefix-quarantine",
    "release-tenant-resources: grace-period delete, ownership-guarded purge, quarantined dual-family prefix release, /verify eligibility",
    "tenant-suspend-resume: suspend scales to 0 and denies relay; resume restores",
    "per-tenant-headscale-version: per-tenant digest-pinned image, roll forward",
    "lifecycle-acceptance: threat model, e2e LC-1..LC-7, SEC-9, DB-1..DB-3, regression, security review",
    "lifecycle-operator-docs: runbooks and limitations for delete, suspend, upgrade, flags, CI"
  ],
  "exclusions": [
    "Relay hardening: derper HA, certificate reload, accept-loop flood limiting (G-02, next phase)",
    "Production DNS-01 validation (G-03, next phase)",
    "Backup/restore product feature; upgrade rollback",
    "Tenant self-service API; multi-cluster",
    "KBD phantom-row repair (D-08) and review tooling config (D-09): operator tooling"
  ],
  "stage": "execute",
  "stageAuthority": {
    "operations": [
      "author agreed production without generated-code verification"
    ],
    "implementationComplete": false,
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
    "freshness": "Keyed on contract digest, plan revision, per-change spec digest, git tree hash of controlplane/, deploy/ and .github/workflows/controlplane.yml (operator image digest), both headscale build digests, tailscale-client and derper image digests, Envoy Gateway, cert-manager and k3d versions; any product change after the boundary re-runs the full packet into a new dated folder; docs-only changes re-run only the docs reading; history preserved",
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
    "consumption": "UNKNOWN; recover original canonical/evidence receipts before execution"
  },
  "unresolved": {
    "boundaryObligations": {
      "change:lifecycle-operator-docs": {
        "key": "change:lifecycle-operator-docs",
        "receiptId": "18ac8e1a51156c4d610358023e8f6b7e52a1066ab2683927520c338234b2359f",
        "boundary": "change",
        "subject": "lifecycle-operator-docs",
        "sourceRevision": 315,
        "exactSignal": "Starting change 7 out of 7: lifecycle-operator-docs"
      },
      "phase:tenant-lifecycle-hardening": {
        "key": "phase:tenant-lifecycle-hardening",
        "receiptId": "8134b9da5b182f8838f3bb80f54af44d51ef6f69994195c7b82362eb767e20bb",
        "boundary": "phase",
        "subject": "tenant-lifecycle-hardening",
        "sourceRevision": 210,
        "exactSignal": "Starting phase 3 out of 3: Tenant lifecycle and hardening"
      }
    },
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
  "status": "RESOLVED_REFERENCES",
  "blockers": []
}
```
