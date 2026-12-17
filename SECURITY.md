# Security policy

saint holds API credentials and decides what a sandboxed agent may reach, so a
bug in it can cost someone their keys or their repository. Reports are welcome
and will be taken seriously.

## Reporting a vulnerability

Use GitHub's private vulnerability reporting: **Security → Report a
vulnerability** on this repository. That opens a private advisory visible only
to the maintainers.

Please do not open a public issue for a security bug, and please do not include
a working exploit in the first message — a description of the class of problem
and how to reproduce it is enough to start.

There is no bounty. This is a single-maintainer project; expect an
acknowledgement rather than an SLA.

## Supported versions

There are no released versions yet. Only the current `main` is supported,
for the documented Apple-silicon macOS / Apple `container` integration.
Source tests on another operating system do not qualify that runtime there.
The [evidence matrix](docs/design/runtime.md#evidence-and-release-gates)
separates implemented behavior from experimental and unverified work.

## What saint claims, and what it does not

Reports are most useful when they are about a boundary saint actually asserts.
These are the claims worth testing:

- A guest never holds an upstream API key in key mode. The proxy strips the
  session's token and injects the real credential on the host side.
- A session's proxy token identifies exactly one session and cannot be used to
  read another session's usage, credentials, or traffic.
- The host-authoritative copy of a session's token lives outside every mount, so
  a guest cannot rewrite its own identity.
- Repository mounts are bounded by configured mount roots.
- saint's own inspection of a mounted repository never executes anything the
  guest can write there. A guest controls the repository's `.git/config`,
  hooks and `.gitattributes`; when saint runs git on the host to read branch
  and status, git does not read that repository's configuration. This covers
  saint, not your own later `git` commands in that repository, which run its
  configuration as git always does.
- A session's guest reaches the network only through saint's proxy. Each
  session runs on its own internal container network, which has no route out
  and no resolver (measured in `docs/research/spikes.md`); the proxy allows the
  shipped and saved hosts, asks about any other, and refuses when nobody
  answers. A guest that ignores the proxy variables, uses a non-HTTP protocol
  or resolves names itself gets no network, not an unobserved one.
- One session's guest cannot reach another session's microVM: they are on
  different networks.
- A session's proxy token is accepted only on its own network's listener.
- The forward proxy refuses loopback and link-local targets, including the
  cloud metadata address.

These are **not** claims, and a report that they fail is a documentation bug
rather than a vulnerability:

- **The proxy does not inspect TLS.** For forward-proxied traffic it sees
  hostnames and byte counts, never content. Data leaving through a host the
  policy allows is not visible to saint.
- **A host you allow is allowed for every session, and for everything on it.**
  The policy is per hostname: it does not see paths or content, so data can
  leave through any allowed host, the shipped ones (GitHub, the package
  registries, the provider APIs) included. GitHub's user-content hosts
  (`raw.githubusercontent.com`, `objects.githubusercontent.com`), which serve
  any account's files, are not shipped allowed: the first request asks. Claude Code's telemetry hosts are
  shipped allowed too, and a Datadog intake accepts logs for any Datadog
  account, not only Anthropic's; `saint telemetry off` refuses them.
- **Sessions created before per-session networks** stay on the runtime's shared
  network, with ordinary internet access and reachable by each other, until
  they are recreated. The claims above are about sessions saint creates now.
- **The host itself is reachable on the session's gateway.** Only the proxy
  port is meant for the guest, but any other service the host listens with on
  all interfaces is reachable from it too, as on any container network.
- **Subscription mode puts a real credential inside the guest.** This is
  inherent, not a defect: a gateway credential replaces the subscription and
  bills per token, so plan billing requires the guest to hold its own token. The
  interface says so where the choice is made. Key mode is the mode where the
  proxy holds custody.
- **The microVM is the isolation boundary, not the agent's own permission
  prompts.** Sessions created with permissions skipped are behaving as
  documented.

## Execution modes and trusted components

The supported execution path runs the full agent in a guest. In key mode the
host proxy obtains and injects the upstream API key; the guest receives a
session token. In subscription mode the guest receives a real Claude token
and the proxy forwards it. A compromised guest may use or disclose that token
through allowed destinations. Deleting a session revokes its proxy identity;
it does not revoke the upstream subscription credential.

A host-controller/offline-tool mode is planned, not implemented: the controller
would hold provider credentials on the host and submit bounded tool operations
to the guest. Its security assessment must cover tool inputs, outputs, mounts,
network access and controller behavior. Full guest-agent tests cannot establish
that mode's credential custody or isolation, and isolation of a tool cannot
protect host-side controller actions.

The host OS, virtualization runtime, guest kernel, images and host credential
sources are trusted dependencies. A VM still needs patched kernels and images;
Rust does not remove those obligations or prove absence of leaks, races or
logic errors. Rust lifecycle adoption requires crash/recovery and concurrent
controller evidence, artifact integrity and compatible upgrades, and native
qualification before any support claim. See
[#67](https://github.com/montcao/saint/issues/67),
[#69](https://github.com/montcao/saint/issues/69) and
[#66](https://github.com/montcao/saint/issues/66).

Selected writable mounts remain exposed to the guest. Host processes that
later execute guest-modified files are outside the VM boundary. Config sharing
is an explicit opt-in with an allowlisted snapshot; it is not permission to
forward MCP credentials, SSH-agent authority or arbitrary host secrets.
Per-session strict configuration and immutable egress policy remain planned
in [#61](https://github.com/montcao/saint/issues/61) and
[#59](https://github.com/montcao/saint/issues/59); current saved host approvals
apply globally. Least privilege is a design requirement, not a claim that
these pending controls already exist.

## How the code is checked

- `govulncheck` runs on every pull request and weekly (`make vulncheck`). It
  reports known vulnerabilities only where saint's code can reach them.
- `go.mod` pins a patched Go toolchain, so a build from source, including the
  one `herdr plugin install` runs, uses it rather than an older local Go.
- Fuzz tests cover what a guest controls: request targets, the headers that
  carry a session token, host rules and the loopback guard. Their seed inputs
  run in `make check`, and the weekly run fuzzes each for two minutes
  (`make fuzz`).
- The test suite runs under the race detector, with a stress test that drives
  many tunnels at once while the saved policy changes.

## Experimental Rust checks

The Security workflow audits `rust/saint-core/Cargo.lock` on pull requests,
main pushes, weekly runs and manual dispatch. It installs cargo-audit 0.23.0
with its locked dependencies and requires a fresh RustSec database fetch.
Advisories, informational warnings and fetch failures fail the job; none are
ignored. Locally, install that pinned scanner and run `make core-audit`.
The Rust audit job has read-only repository access and does not publish artifacts.

This checks known dependency advisories, not correctness of lifecycle recovery,
absence of memory leaks or races, native isolation, or the Rust compiler itself.
`make core-check` separately runs format, clippy and tests. The experimental
executable remains not ready until its runtime and recovery gates are met.

## Handling of secrets in this repository

Every credential-shaped string in the tests is a fixture. If you believe you
have found a real key, token, or personal detail committed here, report it
through the same private channel rather than opening an issue.

### Explicit session destination policy

An explicitly selected [session network policy](docs/guide/session-network-policy.md)
replaces installation-wide and shipped destination rules for that session,
including provider API routes before credentials are accessed. Approvals are
bound to its policy, request, destination and deadline and grant only a current
request group. The external provider uses the private host control socket;
malformed, expired, disconnected or absent approval providers deny access.
Model API authorization remains a separate credential boundary. This does not
claim native network qualification or replace the planned Rust runtime gates.
