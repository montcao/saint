# Tech debt

Known gaps in the code and the harness, what would close each, and whether it
needs the owner's decision. Product limits that users should know about are
stated in `docs/guide/configuration.md` (Known limits) and `SECURITY.md` (what saint does not
claim); this ledger points at them rather than repeating them.

| Gap | What would close it | Decision |
|---|---|---|
| Nothing refuses repo-wide staging (`git add -A`, `git add .`), which `docs/operations/workflow.md` forbids. Git has no hook that runs on `git add`. | An agent-host hook (for example a Claude Code `PreToolUse` hook) that rejects those commands. | needed: host settings are untracked by choice (next row) |
| Agent host settings (`.claude/`, `.cursor/`) are untracked by design, so sandbox and permission bounds are per developer rather than versioned. | Track a shared settings file that denies reads of `.env*` and key files, leaving per-user files ignored. | needed |
| No end-to-end check against a real `container` runtime: start the service, create a session, list it, stop it. | A script for a macOS host with `container` installed. Hosted CI runners cannot run it. | deferred: to be planned before it is built |
| No quality grade per area. | A document under `docs/plans/` grading each package with evidence (tests, known defects). Not written yet, because a grade without evidence would be invented. | none needed |
| `internal/usage` is imported by nothing since the TUI was removed, and token totals exist only in the journal. | Use the meter for per-session totals in `saint ls`, or delete the package. | none needed |
| The pane's blocked message is passed to herdr with `--message`, but herdr 0.9.5's CLI does not return it, so that it is shown was not observed. | Check in a herdr client, or a herdr version that exposes it. | none needed |
| herdr's own controls for creating a pane or tab (the sidebar's "new" button and its menu) cannot offer a saint pane: herdr's plugin manifest has no way to add an entry there, so a saint pane opens only from the keys the setup pane binds or `herdr plugin action invoke`. | An extension point in herdr that lists declared plugin actions in that menu, discussed upstream in [herdrdev/herdr discussion #3183](https://github.com/herdrdev/herdr/discussions/3183). If it reads action `contexts`, saint's `new` and `new-codex` actions may need only a context added. | none needed |
| Every session takes one `/24` from the runtime's address pool for its network, and saint does not know how many the pool holds. | Measure the pool, and say so in `saint doctor` when it is near full. | none needed |
