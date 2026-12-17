# Configuration

Reference for what the [README](../../README.md) leaves out: who pays for a
session, where secrets live, what a session can see and reach, and what the
token counts mean. Settings live in `~/.saint/config.json`.

`~/.saint` is the state directory: config, sessions, tokens and the request
journal. Set `SAINT_HOME` to an absolute path to use another one, for example
to run a second copy of saint from another checkout without either touching
the other's sessions or proxy. Set it in the environment herdr is started
from, so the panes and the proxy they start all see it. Paths below that say
`~/.saint` mean the state directory.

## Which runtime these settings configure

These settings configure the current Go CLI/proxy and full guest-agent path
on Apple `container`, used by herdr and `saint new`. Plain-terminal use is
available, but it is not the planned versioned headless controller protocol.
GhostCTO integration, Rust-owned sessions and host-controller/offline-tool
execution are not enabled by these settings. See the
[runtime definition](../design/runtime.md) before choosing an integration.

Installation credential mode remains a preference: `subscription` may fall
back to API-key mode. Per-session constraints below override that preference.
Egress approvals remain installation-wide; immutable per-session egress policy
is tracked in [#59](https://github.com/montcao/saint/issues/59).

## Strict per-session requests

The Go CLI accepts caller-enforced constraints without changing installation
preferences:

```sh
saint new -require-auth subscription -clean -preflight ./project
saint new -require-auth subscription -clean ./project
saint new -require-auth key -skills= ./project
saint inspect SESSION
```

`-require-auth subscription` refuses unavailable, expired, near-expiry or
inconsistent credentials before creating the microVM; it never falls back to
API-key billing. `-require-auth key` requires the runtime's provider key. Codex
supports key mode only. A constrained request's `-credential` selector may be
`api-key`, `claude-code` (the host's existing login), or `subscription` (the
installation's approved subscription slot); omitted means the installed
selection. Arbitrary host credential locators are not accepted in constrained
requests. Changing a global default does not change a retained session's mode
or subscription source on renewal.

**Custody differs:** key mode keeps the upstream key in the host proxy;
subscription mode copies a real token into the guest. The latter is not an
equivalent secret-isolation boundary.

`-clean` excludes inherited host Claude configuration, git identity and default
skills. `-skills=` explicitly selects no skills; omission inherits defaults
unless clean. `-skills=review,build` selects those configured, reviewed skills,
including with clean mode. Explicit selection also excludes the separate
inherited Claude skills tree. Named skills still obey `skills_root` and mount
restrictions. Sharing other Claude configuration uses the existing filtered
snapshot only when the installation has enabled it and clean is absent.
No MCP credentials, SSH-agent forwarding or additional provider authority are
introduced. Project files inside explicitly mounted repositories remain
visible, including any project-local agent configuration: clean controls host
imports, not the contents of the project.

Supplying any of these constraints freezes the resolved configuration choices
and retains private skill snapshots. Attach and renewal refuse missing or
modified snapshots, revoked sharing, changed shared git identity, invalid
policy records, unavailable required keys and incompatible proxy versions.
Known expired or near-expiry guest tokens require renewal before attach.
Source skill edits do not mutate a retained snapshot; create a new session to
review and adopt those edits. Renewal preserves the retained choices, and is
refused while a pane owns the session. Stop and detach before renewing. Existing
sessions without a saved policy keep their legacy configuration behavior.
Saint state must not overlap a project mount; constrained sessions also refuse
older recorded mounts that expose that state.

Skill validation and copying are bounded: at most 128 selected names, 2 MiB per
file, 32 MiB and 8,192 entries across selected skill trees, and 64 directory
levels. Symlinks and special files are refused. Shared Claude configuration
continues to apply its allowlist and size limits.

`-preflight` emits credential metadata JSON and does not create a VM. It is a
point-in-time credential check, not authorization of mounts or a reservation;
creation checks again. `inspect` reports the saved session metadata. Both
allowlist `mode`, `custody`, `expires_at`, `constrained`, `host_config` and
`forwarding`; neither emits tokens, source locators, account identifiers or host
paths. Unknown expiration is `null`; legacy host-configuration state is also
`null`. Forwarding is `none`. A compatible proxy is required before constrained
launch or renewal; an older running proxy must be updated and restarted after
its sessions have stopped. These CLI controls do not enable the pending Rust
controller protocol.

## Known limits

- No signed releases, so a session whose proxy the macOS firewall blocks asks
  to let saint through it (`saint firewall`; macOS asks for your password in
  its own dialog). The proxy runs from a fixed
  copy at `~/.saint/bin/saint` so the exception is not tied to herdr's install
  folder; whether it survives that copy being replaced by an update is not yet
  measured.
- Token counts carry no cost figure, and will not match the agent's own (see
  [What the token counts mean](#what-the-token-counts-mean)).
- OpenAI context windows are unlisted, so Codex sessions show counts without a
  percentage.
- Network decisions are per hostname, for every session at once: an allowed
  host is allowed for all of them, and saint cannot see what is sent to it.
- A session started outside herdr (`saint new` in a plain terminal) has nobody
  to ask, so any host not already allowed is refused; use `saint allow`.
- Sessions created before each session had its own network keep the shared
  network, with open internet access, until recreated.
- Which account subscription traffic bills is visible only on claude.ai.

## The API proxy

Every session's API traffic goes through a local proxy, which authenticates it,
attributes it to a session, and meters it. What it does with credentials
depends on the session's mode.

### Who pays: `key` vs `subscription`

| | `key` | `subscription` |
|---|---|---|
| Credential lives | on the host, in the proxy | in the guest |
| Guest sends | a random per-session token | its own Claude OAuth token |
| Proxy does | strip it, inject the real key | forward it untouched |
| Billed to | the account owning the API key, per token | your Claude plan |

**You cannot have both properties.** A claude.ai subscription is billed as the
plan only while Claude Code holds it and the gateway forwards it verbatim; a
gateway that injects its own credential replaces the subscription. So in `key`
mode the proxy is a credential boundary, and a compromised agent never sees a
real key. In `subscription` mode it is **an observer, not a boundary**: the
guest holds the subscription token. That is the price of plan billing, and
saint states it rather than implying it away.

Attribution survives either way: in `subscription` mode the session token
travels in `x-saint-session` (set through `ANTHROPIC_CUSTOM_HEADERS`) and is
stripped before the request leaves the host. The mode comes from the session
record, not the request, so a guest cannot talk the proxy into handing over a
real key.

`proxy_auth` in `~/.saint/config.json` selects the mode:

| Value | Meaning |
|---|---|
| `auto` (default) | subscription when a token resolves, otherwise `key` |
| `key` | always the API key |
| `subscription` | prefer the subscription; fall back to `key` with a warning |

The mode preference is shown by `saint auth` and `saint doctor`; the pane
reports the resolved credential custody before launch. Under `auto`, an
unavailable subscription can fall back without a warning. Codex sessions are
always `key`.

### Setting up

Credential setup is per install. Keychain access and agent consent can still
require prompts; Saint does not ask users to paste credentials for every session.

```bash
saint auth              # what is set, and which account new sessions bill
saint auth claude       # store a Claude subscription token
saint auth anthropic    # store an Anthropic API key
saint auth openai       # store an OpenAI API key
saint auth mode key     # auto | key | subscription
saint auth clear claude
```

For subscription billing a session picks one of two credentials:

| Credential | Lifetime | Setup |
|---|---|---|
| `live login` | hours | none; saint reads your existing Claude Code login |
| `stored token` | one year | `claude setup-token`, then `saint auth claude` |

saint reads the live login at creation or explicit credential renewal and
copies its token into the subscription guest; macOS may prompt for keychain
access. Sessions using the same subscription source inherit its upstream authority;
API-key and Codex sessions do not receive that subscription token. The
short-lived token shrinks the blast radius in time, hours of exposure rather
than a year, not in scope. Only saint's per-session proxy token
is unique, and deleting a session revokes it.

A session gets **whatever life is left** on the live login at creation. Under
fifteen minutes saint refuses that subscription credential, tries another
eligible source when configured to do so, then falls back to key mode if none
is usable during creation. Renewal of an existing subscription session refuses
the operation instead of changing its billing mode.

**A session's credential is a copy.** It is written into the container's
environment at creation and never sees a refresh, which is why the plan login
can have hours left while a session's credential has expired. Create a new
session or explicitly renew the credential. Renewal replaces the container:
repositories are host mounts and survive, but guest-only files and in-memory
state do not.

The token reaches the container through `container run --env-file`, never argv,
from a 0600 file removed as soon as the run returns and never written into the
guest-writable session directory.

### Where secrets live

Each credential names its own store in `~/.saint/config.json`:

```json
"credentials": {
  "claude_subscription": "op://Private/Claude Code/token",
  "anthropic": "keychain",
  "openai": "cmd:my-secret-script"
}
```

| Spec | Source |
|---|---|
| `keychain` or omitted | macOS Keychain, under the credential's own name |
| `keychain:<account>` | macOS Keychain, explicit account |
| `op://<vault>/<item>/<field>` | 1Password, via the `op` CLI |
| `cmd:<command>` | the single line a command prints |

A `cmd:` entry runs code from your own config file, the same trust boundary as
Claude Code's `apiKeyHelper`: anything that can edit `~/.saint/config.json` can
already run code as you. Output of more than one line is rejected.

In key mode the host-authoritative copy of each session token lives in
`~/.saint/tokens/`, which is **not** mounted into any container, so a guest
cannot rewrite its token to impersonate another session. Two sessions
presenting the same token are both refused.

### Proxy settings

The proxy starts on demand, the first time a session needs it, and keeps
running in the background; its output is in `~/.saint/proxy.out`. If it stops,
containers keep running but their agents lose API and network access until a
pane or `saint attach` starts it again. `saint proxy` runs it in the foreground.

The proxy listens on each running session's own network, on that network's
gateway, which exists only once the session's container runs. A pane (or
`saint new` and `saint attach`) asks the running proxy to listen there through
its control socket, `~/.saint/proxy.sock`; a proxy that restarts listens on
every running session's network by itself. `saint doctor` asks the proxy which
networks it serves and checks each can be reached.

Each session's guest is given the proxy's address, port included, when the
session is created, so changing `proxy_port` strands existing sessions until
they are recreated.

| Key | Default | Meaning |
|---|---|---|
| `proxy_port` | chosen once per state directory | listen port; a free port is picked on first run and written here, and a value you set is kept |
| `proxy_bind` | `auto` | only for sessions from before per-session networks: where the proxy listens for them; `auto` is the gateway of `proxy_network` |
| `proxy_network` | `default` | only for those older sessions: the shared network they run on |

## Network access

Each session runs on an internal container network of its own. Measured on
Apple `container`, a guest there has no route out and no resolver
([spikes](../research/spikes.md)): its only way to any host is saint's proxy,
on its network's gateway. The guest's `HTTP_PROXY` and `HTTPS_PROXY` (both
cases) point there, with the session token as the proxy password. Sessions
cannot reach each other's microVMs, and a session's token is accepted only on
its own network.

Every host a session asks for is decided in this order:

| | Result |
|---|---|
| on `proxy_deny_hosts` | refused, never asked |
| on `proxy_allow_hosts` (your saved hosts) | allowed |
| shipped with saint: the provider APIs, GitHub (`github.com` and `codeload.github.com`, not its user-content hosts), npm, PyPI, the Go proxy, crates.io, and Claude Code's updater and logging intake | allowed |
| anything else | asked in the session's herdr pane |

When a host is asked about, the session's pane is marked **blocked** with the
host in the message, and a prompt opens in a split below it. saint does not
move you there: the blocked status is the signal, and focus stays where you
left it.

- **Allow always** lets the request through and saves the host for every
  session, running ones included.
- **Deny** refuses this request only. It is not remembered.
- Esc, `q` or closing the prompt deny. So does no answer within 2 minutes:
  the request fails with a 403 rather than hanging.

Keys pressed in the moment after the prompt appears are ignored, so a key
pressed while clicking into it cannot answer a question you have not read. Once nothing is waiting, the pane goes
back to herdr's own reading of the agent. A session with no herdr pane, or
whose pane is gone, is refused at once and the reason is written to
`~/.saint/proxy.out`. So is one whose pane ID now names a different pane, as
happens after herdr restarts; reattaching the session records its pane again.

```bash
saint allow                  # saved and shipped hosts
saint allow registry.example # save a host
saint allow '*.example.com'  # a domain and its subdomains
saint allow -rm example.com  # remove a saved host; it is asked about again
```

Saved hosts live in `proxy_allow_hosts` in `~/.saint/config.json`, and a change
applies from the next request. Every decision is in the request journal
(`saint proxy log`) with its reason: shipped allowlist, saved rule, answered,
or no answer. saint sees the host and the bytes crossing; it never sees inside
TLS, so a host you allow can be sent anything.

### Claude Code's own traffic

Claude Code sends metrics and error reports to a Datadog log intake and checks
`downloads.claude.ai` for updates. Both ship allowed (`*.datadoghq.com`, every
Datadog region) so a new install is not asked about them. To refuse them, run
`saint telemetry off`, or the herdr action "saint: turn Claude Code telemetry
on or off":

- The proxy refuses `downloads.claude.ai` and `*.datadoghq.com` for every
  session from the next request, ahead of anything you saved, without asking.
- New Claude sessions start with `DISABLE_TELEMETRY`, `DISABLE_ERROR_REPORTING`,
  `DISABLE_AUTOUPDATER` and `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC` set, so
  Claude Code stops trying. A running session keeps its environment until it is
  recreated; its attempts are refused meanwhile. The last switch also turns off
  `/feedback` and Claude Code's feature flags.

`saint telemetry on` (or the action again) allows them again. The setting is
`claude_telemetry_off` in `~/.saint/config.json`. Allowing Datadog has a cost:
its intake accepts logs for any Datadog account, so an allowed guest could send
data to an account of its own.

## Passive proxy summary

Each attachment requests a one-line title in herdr's own pane display: unique
hosts reached, policy refusals and whether the guest holds a real subscription
credential or only the proxy placeholder. Counts cover observations since the
proxy started, independent of request-journal settings. A host counts only
after a successful connection or upstream response; allowed policy alone does
not establish reachability. Host tracking is bounded and shows `+` at its cap.

Only changes update metadata. No activity pane opens, no focus changes and no
redraw timer runs. Network questions still use herdr's `blocked` state when a
person must act. `saint proxy log --session <session>` provides the full journal
on demand. Live herdr metadata rendering remains unverified on macOS.

## Sessions

### Pane lifetime and conversation resume

New sessions run the agent directly in the guest terminal, without tmux.
Closing the pane, quitting the agent or restarting herdr may end the agent.
The guest filesystem and conversation history are kept. Reopening uses
Claude Code `--continue` or Codex `resume --last`, and does not repeat the
initial prompt. An attached start restarts the stopped container.

saint reports a reattach command through herdr's report-agent interface.
Whether herdr restores plugin-reported commands has not been verified on a
Mac. If a restart leaves a plain shell, run `saint attach <session>` there.
Resize, scrollback, pane-close and restart behavior remain unverified.
Existing tmux sessions retain their legacy attach path; new direct sessions
produce no tmux transcript. A session with no saved conversation yet cannot
promise a conversation to resume.

### What a session can see

A guest can read and write every directory mounted into it, so what gets
mounted is the real boundary. A directory does **not** have to be a git
repository; it only has to sit under a **mount root**. `mount_roots` in
`~/.saint/config.json` names them, and empty means your home directory:

```json
"mount_roots": ["~/Dev", "/Volumes/work"]
```

Refused regardless of the mount roots, after resolving symlinks:

- system directories: `/etc`, `/usr`, `/bin`, `/sbin`, `/proc`, `/sys`, `/dev`,
  `/System`, `/Library`, `/Applications`, `/opt`, `/nix`, `/Network`, `/cores`
- `/tmp` and `/private/tmp`
- your home directory itself, and `~/.saint`
- credential and tool-state directories: `~/.ssh`, `~/.aws`, `~/.gnupg`,
  `~/.config`, `~/.claude`, `~/.cursor`, `~/.docker`, `~/.kube`, `~/.gcloud`,
  `~/.azure`, `~/.npm`, `~/.gem`, `~/.cargo`, `~/Library`

What a session can reach on the network is in
[Network access](#network-access).

### Your Claude Code setup inside a session

**Off until you turn it on.** A new session starts with none of your Claude Code
setup and no git identity. To share it with new Claude sessions:

```bash
saint claude-config on    # share with new sessions
saint claude-config off   # stop, including when a session renews
saint claude-config       # say which it is and what is shared
```

**What turning it on exposes.** The agent can read everything shared. It can
also send what it reads out through any host its session may reach, the same as
your own agent on the host could. Turning it on is how you approve that.

`~/.claude` is never mounted, because it also holds every prompt you have typed,
every transcript and your login state. Instead, when a Claude session is
created, saint copies a filtered snapshot into `~/.saint/guest-config/<session>`
and mounts it read-only. The agent sees it as its own `~/.claude`. If
`CLAUDE_CONFIG_DIR` is set, saint copies from there instead.

Everything is denied unless it is on this list:

| Copied | Not copied |
|---|---|
| `CLAUDE.md` | `~/.claude.json`: your account and MCP servers |
| `settings.json`, reduced to `model`, `outputStyle`, `autoMode`, `tui`, `language`, `alwaysThinkingEnabled`, `cleanupPeriodDays`, `includeCoAuthoredBy`, `spinnerTipsEnabled`, and the `deny` rules of `permissions` | settings keys that hold secrets or run commands: `env`, `apiKeyHelper`, `hooks`, `statusLine`, plugins, every MCP key, and permission `allow` rules (they record approved commands word for word, and a command can carry a token) |
| `skills/<name>/`, only folders Claude Code would load as a skill (a skill file at their top level) | history, transcripts (`projects/`), credentials, plugins |
| `agents/`, `commands/`, `output-styles/` | symlinks at any level, including a skill installed as a link to a folder elsewhere (the folder's other files would cross with it), and files that look like credentials (`.env`, `*.pem`, `*.key`, `id_*`) |

- **Sharing a linked skill:** copy its folder into `~/.claude/skills` instead
  of linking it.
- **Size limits:** each file is limited to 2 MiB and the snapshot to 32 MiB.
- **Skipped files:** anything left out is named in saint's log, with the reason.
- **MCP servers stay off.** Their definitions often carry tokens.
- **It's a snapshot, not a live view.** A change on the host reaches new
  sessions only. Renewing a session's credential keeps the copy the session
  was created with, for the same reason a changed skill blocks renewal: nobody
  reviewed the new version for that session. Turning sharing off applies at the
  next renew.
- **`settings.json` is a copy.** The agent can change its own copy, but the
  snapshot replaces it each time the session starts, so the host stays the
  source.
- **Commits carry your name.** The guest gets your git `user.name` and
  `user.email`, and nothing else from your git configuration, as
  `GIT_AUTHOR_*` and `GIT_COMMITTER_*`.

### Permissions and pinned runtimes

By default the agent edits without asking: the microVM is the boundary, and an
agent that stops to ask before every edit inside its own sandbox is mostly
friction. Use `saint new -ask` when the mounted contents matter more than the
speed. herdr panes always skip prompts.

saint does not accept Claude Code's bypass-permissions screen for you. The first
time a session starts, Claude Code asks, and accepting it is your statement that
the microVM, not the agent's prompts, is the boundary.

The images install native agents rather than Node packages. They retain a
shell, core utilities, certificates, curl, git, the SSH client, ripgrep, less,
python3 and tmux for existing sessions. Agents are root-owned and run as the
unprivileged `agent` user. Sessions run with `DISABLE_UPDATES=1` so an agent
cannot fetch and execute a new version of itself inside the sandbox. Codex is
installed from the version and architecture checksums in
`images/codex/runtime.lock`; update it by bumping that file and rebuilding.

Every new Claude session resolves the installed `claude` executable on the
host's `PATH` and reads its exact stable version. This is the installed CLI,
not necessarily the version of a host agent that is already running. Saint
validates the version and builds or reuses a Linux image keyed by that version,
guest architecture and the SHA-256 identity of the image recipe. Creation
prints the selected version, cache reuse or build progress, and the guest
verification result. A first build can take several minutes. `saint doctor
--build-images` prepares the current host-matched Claude image and the Codex image.

**What pins the Claude binary.** Before a build, saint asks the npm registry
for the sha512 it publishes for that exact version's native Linux package, and
the build refuses a download that does not match it. There is no checksum in
the repository for Claude, because the version is whatever the host has
installed: the guarantee is that the guest gets the same artifact the registry
serves for the host's version, the source the host's own install trusted, and
not a fixed artifact reviewed ahead of time. Codex keeps the stronger
repository pin.

The build context contains only the Dockerfile embedded in the Saint binary;
the current project cannot replace it. No host executable, repository,
private Claude configuration, npm configuration, credential or SSH agent enters
the image. Exact-version installation or Linux compatibility failure stops
creation with an actionable error; Saint never selects `latest` or another
Claude version. Cached images are also verified by running the guest executable
on a temporary internal network without project mounts or provider credentials.
The session bootstrap checks that exact version again before agent launch.

Session metadata records `agent_version`, `image`, `image_recipe`,
`image_digest`, `guest_architecture` and the resolved host executable path.
Session creation and renewal use the verified immutable image digest. Cache
inspection errors stop creation rather than rebuilding over an existing tag. `saint list` displays
`claude@VERSION`. Start, attach and credential renewal retain the starting
version; a new session resolves the host CLI again. Legacy records with no
version metadata remain unknown and keep their legacy image behavior.
Saint does not update the host CLI or change global Claude settings.

Builds use Apple's existing builder service. Saint does not stop or delete a
shared builder or clear images used by other sessions. If image verification
fails during cancellation, its error names the owned verification resource
that may need inspection; do not prune unrelated containers or networks.

Parity reports distinguish `installed_host_claude_version` from
`observed_host_agent_version` and `observed_saint_agent_version`. Supply the
latter two with `-host-agent-version` and `-saint-agent-version` only after
checking the relevant startup banner or saved session identity. Omitted running
versions remain `unknown`; matching installed CLIs is not proof of parity.

### Cleaning up build resources

Apple `container` uses a shared `buildkit` VM for image builds. `saint doctor`
reports whether it is running and the allocated size of its container
directory when available. Run `container builder stop` once every build on
the host has finished. This stops the VM and keeps cached data and images.
saint cannot establish exclusive ownership: another build may begin using
the builder even if it was idle before saint started. When removing saint,
check the builder separately from session microVMs and images.

### Agents and providers

| Agent | Provider |
|---|---|
| `claude` | Anthropic |
| `codex` | OpenAI |
| `hermes` | planned, not yet integrated |

Only the two providers above go through the proxy's credential path. Any
other provider an agent calls is ordinary forward-proxied traffic: asked
about like any host, never given a credential by saint, and not metered.
Widening the credential path is deliberately not the answer; the closed list
is what stops a credential-injecting hop becoming a pivot.

## What the token counts mean

saint counts what crossed the proxy. The agent counts its own conversation.
They will not agree, and the gap is not a bug.

- **Each request is counted in full.** A Claude Code turn re-sends the whole
  history, mostly as cache reads, so summing a long session's records gives
  roughly *conversation size × turns*: large, correct, and matching nothing
  the agent shows.
- **saint meters requests the agent does not show you**, such as title
  generation and subagent calls under the same session token.
- **Cache tokens are separate counters**: `in`, `out`, `cache read` and
  `cache write` are recorded per request.

saint publishes no cost figure. Prices differ by model, by cache read versus
write, and by billing mode.

Metering is observation only: it never rewrites a response, and a parse failure
abandons the measurement, never the request. Prompts and completions are never
retained; only counters and the model name survive.

### The request journal

Per-request records and usage go to `~/.saint/proxy.jsonl`, read back with
`saint proxy log` (`--session`, `--json`, `-n`). The journal holds session IDs,
methods, paths, providers, auth modes, statuses, durations and token counters.
Never a credential, a session token, a prompt or a response body.

Writing never blocks a request; a full queue drops records and writes the count
of drops as its own record rather than leaving a silent gap. It rotates by
size:

| Key | Default | Meaning |
|---|---|---|
| `proxy_log_requests` | `true` for a new install | write per-request records; usage is always written |
| `proxy_log_max_bytes` | `4194304` | rotate at this size |
| `proxy_log_keep_files` | `5` | files retained, so at most ~20 MiB |


### Disposable version verification

From the checkout, run `go run ./scripts/verify-host-version -live` to create
two credential-free disposable sessions through the production creation path.
This explicitly permits building the host-matched image if absent. The tool
queries each guest executable, retains private synthetic evidence and removes
only its session containers/networks. It retains the shared image cache and
builder; no existing panes, configuration or credentials are used. Success
verifies version matching and image reuse, not model calls or interactive parity.

The image cache and Apple runtime are trusted host state. Before execution,
saint registers or validates the runtime's local repository@digest reference.
An external process deleting that reference between inspection and execution
can still cause a registry lookup; the digest remains fixed. Do not mutate
active session image references externally.

### Bounded proxy event replay

`saint proxy log -replay -session SESSION -n 50` returns a version-1 JSON
page in journal order, with opaque event cursors, observation timestamps,
record types and HTTP status where observed. Pass the returned `cursor` with
`-cursor` to continue. Cursors are bound to a session; they are identifiers,
not authorization. Access relies on the private host state directory.

This is a finite snapshot interface, not a live subscription. Pages contain
at most 1000 events; input is limited to 16 regular journal files of at most
8 MiB each. Larger files fail explicitly. Slow output consumers never block
the proxy writer. Existing journal retention and request-recording settings
still apply. Events exclude paths, payloads, headers and credential values.

`gap: true` means continuity cannot be established: legacy records without
IDs, dropped or malformed records, truncated retention, or an unavailable
cursor. A missing cursor returns an empty cursor; restart replay without a
cursor to obtain retained history. Deduplicate by event cursor when retrying.
Rotation or concurrent writes can cause a gap; this is not an atomic audit
snapshot. Proxy restart preserves persisted event identities.

This interface currently reports proxy observations only. Lifecycle events,
live subscriptions and native reconnect qualification remain outstanding;
network events do not establish agent progress, completion or confirmed stop.
