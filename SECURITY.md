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

There are no released versions yet. Only the current `main` is supported.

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
The workflow has read-only repository access and does not publish artifacts.

This checks known dependency advisories, not correctness of lifecycle recovery,
absence of memory leaks or races, native isolation, or the Rust compiler itself.
`make core-check` separately runs format, clippy and tests. The experimental
executable remains not ready until its runtime and recovery gates are met.

## Handling of secrets in this repository

Every credential-shaped string in the tests is a fixture. If you believe you
have found a real key, token, or personal detail committed here, report it
through the same private channel rather than opening an issue.
