# Session network policy

An explicit session policy replaces installation-wide and shipped **destination rules** for that session. It does not add a second runtime owner.
The Go proxy is the current adapter; the versioned policy and approval contract
must retain these semantics when validated execution constraints move to Rust
`saint-core` (see [runtime ownership](../design/runtime.md)).

Without policy flags, existing sessions and new legacy sessions retain their
existing installation-wide behavior. `saint allow HOST` is still an explicit
installation-wide action for those legacy sessions; it cannot widen a session
with an explicit policy.

## Select at creation

```sh
saint new -network-mode deny ./project
saint new -network-mode deny -network-hosts registry.example ./project
saint new -network-mode ask -network-provider herdr ./project
saint new -network-mode ask -network-provider external ./project
```

The existing file interface is also supported; do not combine it with network flags:

```sh
saint new -egress-policy policy.json ./project
```

```json
{"version":1,"allow":["api.anthropic.com"],"deny":["blocked.example"],"unknown":"ask","provider":"external"}
```

The file is a no-follow regular file bounded to 64 KiB. Deny rules take priority
and never prompt. At most 128 combined host rules are accepted. For `unknown:
"deny"`, `provider` may be omitted or `none`; for `ask`, select `herdr` or `external`.

`deny` permits only supplied host rules and refuses everything else.
An empty list grants no destinations, including model provider API routes. No approval provider is required.
`ask` permits the listed names and asks its selected provider for other hosts.
An absent provider means denial, never a fallback to a broader policy. Rules accept DNS names, IPv4 addresses, or `*.example.com` for that domain and
its subdomains; URLs, ports and IPv6 literals are refused.
Existing proxy protections against loopback/link-local targets remain enforced.

This policy controls HTTP forward requests, CONNECT tunnels and provider API
destinations before credential access. It does not intercept TLS or constrain
remote content by URL path. Credential mode remains an additional boundary:
a destination approval does not authorize credential changes or billing fallback. Runtime network isolation and the host remain part of the trust
boundary. A writable project must not expose Saint's private state.

Creation freezes a canonical policy with version, SHA-256 identity, unknown-host mode,
provider, allow and deny rules. Changes to installation defaults do not change it.
Renewal retains it. Use a new session to select another policy. A malformed
retained policy, unknown session or incompatible proxy denies access/startup.
An older proxy is not restarted automatically; use an isolated state directory
or schedule an upgrade after its sessions have stopped. Capability version 2
is required for this policy/approval contract; version 1 provided deny-only policy.

A separate owner-only record binds the session ID to its immutable policy. It
is published before the session row and retained after removal to prevent ID
reuse. Missing, malformed, aliased or mismatched required records fail closed;
an interrupted record is never silently repaired. This also detects an older
writer dropping the row's policy field. It does not constrain older proxy binaries:
mixed-version runtime downgrade is unsupported. Use isolated scoped-policy
state rather than sharing it with an older runtime.

Inspect the effective contract without displaying credentials or source paths:

```sh
saint network-policy SESSION_ID
```

The response identifies `session` scope and its precedence. Legacy rows report
`legacy-installation` instead. The policy identity describes the contract; it
is not a signature or permission to edit the host-private session record.

## Herdr approval

For a `herdr` policy, the existing prompt presents **Allow once**, limited to
this session's currently waiting request group, or **Deny**. It cannot save a
global allow. Concurrent requests to the same host/session/policy coalesce;
a subsequent request must ask again. Legacy prompts still explicitly say that
Allow always saves a host for every legacy session.

An external-policy session cannot be answered through the herdr prompt route.
A missing/closed/wrong pane, cancellation or unanswered deadline denies work.

## External host-side approval provider, version 1

Run `saint approvals SESSION_ID` in a host controller. It connects to the
owner-only Unix control socket outside guest mounts; no guest HTTP endpoint is
added. Standard output carries JSON-lines and standard input accepts replies.
Only one provider connection can hold a session at a time. A provider must be
connected before a request arrives, otherwise that request is denied.

The greeting includes `version: 1`, `ok: true`, `scoped_policy: true` and
`provider_expires_at`. Its lease lasts at most two minutes, including idle time;
this is an absolute deadline, not a heartbeat. Reconnect after expiry. A
replacement connection cannot inherit or approve old pending questions.

A question envelope has `version: 1`, `ok: true`, and `question` containing
`id`, `session_id`, `policy_id`, `host`, and `deadline`. Reply with **all** fields:

```json
{"version":1,"id":1,"session_id":"fixture-session","policy_id":"COPY_FROM_QUESTION","host":"target.example","deadline":"COPY_FROM_QUESTION","decision":"once"}
```

`decision` is `once` or `deny`. Copy the exact ID, session, policy, host and
RFC3339 deadline from the question. IDs alone cannot authorize a request.
Replies must be complete newline-terminated JSON objects. Unknown, duplicate,
missing or malformed fields, mismatched tuples, replayed answers and expired
questions deny work; they cannot create saved grants. Question deadlines are
bounded by both the request and remaining provider lease.

Disconnect, malformed frames or lease expiry withdraw that connection's work
before another provider can take the slot. There are at most 128 pending
questions across the broker; exhaustion refuses new questions. Control frames
are capped at 64 KiB. Provider CLI input is also capped at 1 MiB per connection.
No timer emits status messages: output occurs on handshake or new questions.

Decision observations contain session ID, normalized destination, decision and
fixed reason codes, policy identity and scope. They exclude credentials, headers, query strings and
payloads. Proxy traffic is not evidence of agent progress or confirmed stop.

## Qualification

Synthetic tests cover policy identity, restrictive precedence, immutable
retention/renewal, two different sessions, absent providers, one-time grants,
malformed/cross-session/replayed answers, disconnects, partial frames and lease
replacement. They do not establish native herdr acceptance or a network audit.
The protected-state guards in [#72](https://github.com/montcao/saint/pull/72)
must land before scoped-policy release. Native acceptance under
[#73](https://github.com/montcao/saint/issues/73) remains separate from these
source-level contracts.
