# Saint runtime definition

Saint, by Montcao Labs, provides controlled execution for agent-powered
products: selected files, explicit credential custody and mediated network
access inside a microVM. Developers currently use it through herdr or the
Saint CLI. GhostCTO is the planned founder/PM integration. `saint-core` names
an implementation boundary inside Saint, not a third product.

## Scope and platform

The supported source path is current main on Apple-silicon macOS 26+ with
Apple `container` 1.3.0+; the herdr integration requires herdr 0.9.5+.
[Installation](../../README.md#get-started) remains the existing herdr setup.
There are no released versions or signed distribution guarantees yet.
Linux and Windows runtime support, cloud orchestration and a general-purpose
multi-tenant service are not part of this initial scope. Linux source tests
and cross-compilation do not qualify native macOS behavior.

The aim is to let people use coding tools within explicitly granted authority
without repeated credential setup. Security includes acknowledging what the
guest can change: writable projects and any opted-in configuration are exposed.
It does not promise harmless agent output, protection for later host execution
of modified files, or confidentiality from destinations the user allows.

## Execution modes and consumers

| Mode | Implementation and custody | Evidence boundary |
|---|---|---|
| Full guest agent, API key | Current Claude/Codex path; upstream key stays in the Go proxy, guest receives a session token | Proxy tests cover credential substitution and session scope; trust still includes the host, runtime and guest image |
| Full guest agent, Claude subscription | Current Claude path; a real subscription token is copied into the guest and forwarded by the proxy | Different custody from key mode; current creation preferences can fall back to API billing |
| Host controller, isolated offline tools | Planned; host controller would hold provider credentials and invoke bounded guest tools | No implemented adapter or qualified custody guarantee; requires separate tests for outputs, mounts and denial of network access |

Herdr owns pane presentation and user interaction. GhostCTO would own its
application orchestration. Neither should duplicate runtime journals or claim
agent progress from proxy traffic. The current CLI outside herdr is usable,
but it is not the planned versioned headless protocol; unknown egress hosts
are denied when no herdr prompt can answer them.

## Implementation boundary

Today Go owns session lifecycle, the Apple runtime adapter, credentials,
proxy and UI. The staged [extraction](https://github.com/montcao/saint/issues/65)
assigns lifecycle state, durable recovery, resource admission and enforcement
of validated execution constraints to Rust, retaining Go provider/proxy and
CLI adapters. See the [package map](../../ARCHITECTURE.md).

The merged [protocol foundation](https://github.com/montcao/saint/pull/70) adds
bounded private stdio and a pure transition planner, with lifecycle operations
refused as not ready. It is experimental source work, not an installed runtime.
Existing Go sessions must retain one owner until reconciliation and compatible
handoff are implemented. An uncertain operation is not proof of absence:
[#67](https://github.com/montcao/saint/issues/67) requires durable intent,
exclusive ownership, conservative reservations and recovery from late creation.
Neither Rust nor a VM by itself proves freedom from memory leaks, races or
security defects.

## Evidence and release gates

Status here separates supported source behavior, experimental work and
unverified acceptance. Implementation tests are not live qualification.
This inventory was checked on 2026-12-11 against main and the linked work.

| Behavior | Status and evidence | Remaining gate |
|---|---|---|
| Guest-agent CLI/herdr path on Apple container | Supported source path; [sandbox](../../internal/sandbox/applecontainer.go), [session](../../internal/session/service.go), [runtime observations](../research/spikes.md) | Live direct-pane close/restart/resize and full parity are still unverified in [#34](https://github.com/montcao/saint/issues/34) / [#35](https://github.com/montcao/saint/issues/35) |
| Credential custody and session identity | Implemented; [mode tests](../../internal/proxy/auth_mode_test.go), [scope tests](../../internal/proxy/scope_test.go) | Strict per-session billing/config constraints remain [#61](https://github.com/montcao/saint/issues/61); tests do not audit upstream billing |
| Internal session networks and mediated egress | Implemented; [network tests](../../internal/sandbox/network_test.go) plus observations above | Global saved approvals are not immutable per-session policy; [#59](https://github.com/montcao/saint/issues/59) remains open; host gateway exposure is documented in [security policy](../../SECURITY.md) |
| Opt-in configuration snapshot | Implemented allowlist and bounds; [snapshot tests](../../internal/session/guestconfig_test.go) | Actual agent interpretation and remaining forwarding work are separate [#36](https://github.com/montcao/saint/issues/36) evidence |
| Host-matched Claude image | Implemented; [image tests](../../internal/claudeimage/image_test.go), [registry tests](../../internal/claudeimage/registry_test.go), [#54](https://github.com/montcao/saint/pull/54) | Matching versions does not establish interactive/model parity; registry metadata and host runtime remain trusted |
| Rust core and headless consumers | Experimental [#70](https://github.com/montcao/saint/pull/70); readiness false, no lifecycle mutations | Durable recovery [#67](https://github.com/montcao/saint/issues/67), herdr adapter [#68](https://github.com/montcao/saint/issues/68), shared qualification [#66](https://github.com/montcao/saint/issues/66), GhostCTO adapter |
| Rust distribution and upgrades | Unverified [#69](https://github.com/montcao/saint/issues/69) | Same-revision artifact integrity, protocol compatibility, dependency audit, native install/rollback and retained-journal ownership |
| Compressed tool profile | Experimental [#41](https://github.com/montcao/saint/pull/41) | Native qualification [#40](https://github.com/montcao/saint/issues/40); no accepted 10x result or default enablement |
| Replayable controller events | Unimplemented [#60](https://github.com/montcao/saint/issues/60) | Bounded sanitized replay, ordering, gaps and observer backpressure; the existing request journal is not this contract |

Release/support expansion requires exact-revision native evidence for intended
modes, negative isolation and credential tests, crash/restart/concurrent-owner
tests, artifact verification and upgrade/rollback checks. Retained unknown
sessions must not silently lose ownership or admission reservations. A passing
synthetic fixture cannot stand in for these observations.

Success means users can start, observe, stop and recover owned sessions without
unintended authority expansion or duplicate execution, while keeping repository
work intact. Measure startup latency, tool latency, memory and storage separately
against a stated baseline, workload and percentile. A smaller tool disk is not
a smaller memory footprint; shared caches and per-session writable state belong
in storage accounting. Performance targets and the 10x image goal remain goals
until repeatable native evidence meets their stated acceptance criteria.
