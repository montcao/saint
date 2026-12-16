# Headless core protocol v1

Decision: 2026-12-11. Contract for Saint #58; lifecycle implementation begins in
#67. Both GhostCTO and herdr consume this interface. This document distinguishes
the target contract from the bootstrap implementation; it does not assert native
runtime qualification. Saint remains the product; saint-core is its Rust runtime.

## Boundary and migration

Keep the Go CLI, proxy, credentials and agent/pane adapters initially. Rust owns
VM lifecycle and recovery. Consumers own task selection, model conversations,
product decisions, display, repository authorization and publication. Neither
consumer imports implementation packages or reads/writes core journals.

A native Rust library linked separately into Go and Node would avoid a process
hop but duplicate integration and complicate crash/upgrade boundaries. Choose
one executable and a language-neutral protocol instead. No always-on daemon or
public listener is required. Transport permissions do not isolate arbitrary
processes belonging to the same host user; consumer names are namespaces, not
credentials. Guest isolation must keep the executable, control channel and state
outside mounts. Executable and state-root selection are trusted host setup.

Existing Go or GhostCTO sessions keep their recorded runtime owner. Never change
ownership on active or unknown sessions. A new Rust session gets its own namespace
and journal. Stop admitting new Rust work to roll back; keep the compatible core
available to reconcile unfinished sessions. No destructive journal downgrades.

## Transport and envelope

Invoke the trusted executable directly, with no prompt, credentials or command
arguments in its process argv. One process accepts one UTF-8 JSON object followed
by LF on stdin and returns one JSON object followed by LF on stdout, then exits.
The request limit is 65,536 bytes including LF. Oversized, malformed, duplicate
or unknown fields fail closed without echoing input. Stderr contains bounded,
sanitized diagnostics only. EOF before LF is invalid. Additional requests are not
processed; clients must use a new invocation and keep retry IDs unchanged.

```json
{"version":1,"request_id":"request-1","consumer":"ghostcto","command":{"method":"capabilities"}}
```

IDs are 1–64 lowercase ASCII letters, digits, hyphens or underscores. Consumer
is a namespace such as `ghostcto` or `herdr`; it cannot authorize a different
owner. Version mismatch returns `unsupported_version` before any mutation.
Clients first negotiate capabilities and required limits; unknown or unavailable
capabilities never permit a host, network, credential or billing fallback.

Success envelope: version, request_id, status `ok`, result object. Error envelope:
version, request_id (null when invalid), status `error`, code, fixed safe message,
retryable boolean. Success means the request was processed, not that an agent
succeeded. A timeout or broken pipe is an unknown result: query/reconcile with the
same identity; never invent completion or retry under a new operation ID.

Process exit 0 means a structured response was delivered, including a refusal.
Nonzero means transport/implementation failure and cannot prove VM termination.
Consumers bound startup and response waits. A transport timeout cannot cancel
an operation by assumption. Cancellation is a separate stop request.

## Commands

`command` contains method and params (capabilities has no params). Unknown methods
or fields are invalid. The Rust types in `rust/saint-core/src/protocol.rs` encode
these request shapes; tests exercise both consumer namespaces.

| Method | Params | Effect and result in the complete implementation |
|---|---|---|
| capabilities | none | versions, readiness, limits, supported modes and explicitly implemented guarantees |
| create | session_id, operation_id, spec | create a stopped owned VM, never launch an agent; return lifecycle snapshot |
| start | session_id, operation_id | start a previously created session once; return snapshot |
| status | session_id | read current observations without creating/restarting; return snapshot |
| stop | session_id, operation_id | persist cancellation before acting; return snapshot, including pending/unknown |
| remove | session_id, operation_id | remove only a proven stopped, owned VM after create is terminal; retain checkout |
| reconcile | session_id | advance from recorded/runtime evidence only; no automatic create/start |
| exec | session_id, operation_id, argv, stdin, timeout_ms, output_limit_bytes | bounded guest execution only when the advertised mode supports it |

Create spec contains workspace_id and policy_id (references to trusted host
registrations, never arbitrary paths), immutable image_digest `sha256:` plus 64
lowercase hex digits, positive cpu_count, memory_mib and disk_bytes, and explicit
execution_mode (`host_controller_offline_tools` or `guest_agent`). No inherited
credentials, configuration, policy or agent choice is implied by omission.
Missing required fields fail. Registration validates approved roots, symlinks,
mount ancestry, Git metadata protection and image identity before side effects;
the registration mechanism is a prerequisite to live create, not a bypass.

Exec argv is a nonempty array of at most 128 strings; argv[0] is nonempty and no
string contains NUL. Stdin is bounded by the frame size and disallows NUL in v1.
Timeout is 1–3,600,000 ms; output limit is 1–16,777,216 bytes. Arguments are passed
to the guest without interpolation into a host shell. Full execution/streaming
is capability-gated until its adapter exists. Binary stdin and PTY attachment
are not v1 capabilities. Herdr retains its existing pane adapter until a separately
qualified attachment transport exists; attach must never implicitly start/resume.

Target lifecycle snapshot fields: consumer, session_id, runtime_owner,
journal_version, revision, state, create_terminal, cancel_requested,
reservation_held, pending_operation_id, observed_state and evidence_revision.
States are preparing, stopped, running, cancellation_pending, removed or unknown.
Observations are absent, owned_stopped, owned_running, unknown or foreign.
Consumers must not infer progress, task success or billing from lifecycle state.
These snapshots are not yet emitted by the bootstrap executable.

## Idempotency, ownership and recovery

The durable key is consumer + session_id + operation_id. Persist a canonical typed
request fingerprint before effects. Same key/same request returns the recorded
operation; changed method/spec returns `conflict`. Different operations for one
session are serialized under a cross-process lock. A reused session identity
cannot create another VM, even with a new operation key. Request IDs correlate
transport; operation IDs deduplicate effects. Neither is authentication.

Core journals live in private owner-only state outside guest mounts. Intent and
cancel markers must be committed with atomic replacement, file/directory sync
and schema validation before dispatch. Corruption, persistence failure, lock
conflict or unsupported journal version refuse mutation. Stored state is private
core implementation, not a consumer API. An adapter must retain the lock across
save/dispatch/result persistence and reject stale callbacks by command identity.
Every inspect result is bound to the state revision captured before inspection;
a delayed result from an earlier revision is rejected, including an old absence
arriving after create completion. Inspection and effects must be serialized.

An absent VM is not proof that an interrupted create cannot finish later.
Record whether create was dispatched and whether terminal evidence exists.
Command return is evidence only when the qualified runtime contract proves that
return ends daemon-side creation; an arbitrary nonzero exit is not such proof.
Seeing an owned VM proves presence only, not terminal create or shutdown.
Runtime inspect failures, ownership mismatch and ambiguous results stay unknown.
Time, process exit, lease expiry and repeated absence never unlock an uncertain run.

Cancellation is monotonic. A late owned running VM is stopped; confirmed stop
plus terminal create allows removal; a confirmed absence after removal allows
release. Ownership requires trusted journal binding plus validated runtime
identity/labels, never a caller-supplied container name. Preserve checkout data.
Unrelated resources are untouched. A restart can reconcile but cannot silently
launch another agent. No manual force-unlock is in this slice.

Core owns shared resource reservations across both consumers; consumers may
impose stricter limits but cannot release a core reservation. Unknown operations
retain it. Hard disk quotas are a separate advertised capability from sampled
free-space admission. No quota support means refusing a request requiring it.
Mount, policy, budget and credential enforcement must be qualified before create
is advertised. Network-policy, event-replay and strict credential work remain
Saint #59, #60 and #61 respectively.

## Current implementation and next gates

The executable only supports capabilities, reports ready=false and all execution
capabilities false, and returns not_ready for otherwise valid lifecycle requests.
It invokes no container CLI, stores no journals, opens no listener and starts no
worker. The lifecycle library is a pure transition planner, not durable recovery.
Caller-provided observations are for internal adapter use, never a wire API.

Before enabling mutations under #67: implement private durable journals and
cross-process locking, approved workspace/policy registration, authoritative
Apple runtime evidence, resource reservations and the bounded execution adapter.
Test crashes at every persistence/effect boundary, late creation, concurrent
recovery, corrupt/disk-full journals, wrong ownership and cancellation. Native
qualification must record supported runtime/image identities and unresolved
limitations. No Apple-container completion guarantee is claimed here.

Saint #68 adapts herdr, #69 packages compatible binaries and #66 runs shared
consumer qualification; GhostCTO #138 supplies its opt-in adapter. Existing
consumers keep working through the Go/current runtime until those gates pass.

## Error and event vocabulary

Bootstrap errors: invalid_frame, frame_too_large, invalid_request,
unsupported_version and not_ready. The complete runtime also uses not_found,
conflict, busy, ownership_mismatch, unsupported_capability, policy_denied,
capacity_exceeded, journal_corrupt, persistence_failed and runtime_unknown.
Refusals before dispatch carry no successful operation receipt. An error after
possible dispatch retains an operation identity in the journal and must remain
queryable; do not retry mutations under new IDs. Runtime errors never embed
prompts, credentials, command output or arbitrary filesystem paths.

The first lifecycle result is a snapshot, not an event stream. Revision increases
only on persisted changes. A later #60 event stream must preserve scoped sequence
identity, explicit gaps, bounded retention and sanitized fields. Polling status
cannot manufacture an activity event. The bootstrap does not emit snapshots or
claim this event capability.

## Verification

Run `make core-check` for formatting, clippy and Rust tests using the pinned crate
toolchain. The existing `make check` still verifies the Go implementation; CI
runs both. No build/install path selects the Rust executable for existing users.

### Experimental planner journal

The Rust library includes a bounded, version-1 planner event journal. It does
not enable any protocol mutation: capabilities remain `ready:false`. A future
runtime owner must register a dedicated owner-only directory outside every
guest mount, under trusted ancestors. This library does not register workspaces,
validate mounted paths, assign consumer identities or execute commands.

A stable private lock file excludes cooperative controllers across processes.
Journal files are opened relative to the retained directory descriptor, without
following symlinks; shared, nonregular and multiply linked files are refused.
Each transition is replay-validated and checksummed. Before a planned command
is returned, its full history is written to an exclusively created pending
file, synchronized, renamed over the journal and the directory synchronized.
Cancellation survives reopening. Reopening never returns a command to replay.
Same-user host processes remain trusted; the checksum detects accidental
corruption, not an attacker who can rewrite private host state.

Any write failure poisons the current controller. A retained pending file,
missing established journal, invalid schema/history or checksum mismatch fails
closed and requires investigation; no automatic deletion or force-unlock is
provided. History is capped at 4,096 events and one MiB, after which transitions
are refused. Compaction, durable request fingerprints/idempotency and resource
admission remain required before enabling lifecycle mutations. Tests inject
write/sync/rename-boundary failures; they do not prove power-loss durability on
Apple filesystems or establish native VM creation/termination evidence.
