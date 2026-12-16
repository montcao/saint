# Roadmap

Work that is decided but not started, and what each one needs first. Known
gaps with no decision yet stay in [`tech-debt.md`](tech-debt.md).

## Runtime migration and pane policy

Rust `saint-core` is the target for lifecycle state, durable recovery, resource
admission and enforcement of validated execution constraints. The supported Go
runtime is transitional; qualifying it does not reverse the migration. Provider
credentials, proxy and CLI/UI remain adapters. Follow the ownership boundaries
in [`runtime.md`](../design/runtime.md) and [`ARCHITECTURE.md`](../../ARCHITECTURE.md).

Prioritize the pane-policy milestone [#73](https://github.com/montcao/saint/issues/73)
in this order:

1. Review and qualify strict credential/configuration constraints
   [#61](https://github.com/montcao/saint/issues/61) /
   [#72](https://github.com/montcao/saint/pull/72); resolve security findings
   before guest qualification.
2. Implement immutable session-scoped policy and the bounded host approval
   contract [#59](https://github.com/montcao/saint/issues/59), preserving deny on
   missing, expired, replayed or cross-session decisions. Broader installation
   defaults must not override a restricted session policy. Keep the contract
   transferable to Rust rather than introducing a second lifecycle owner.
3. Apply that contract to the named project policy
   [#74](https://github.com/montcao/saint/issues/74) and approval presentation
   [#75](https://github.com/montcao/saint/issues/75), then verified dependency
   preparation [#76](https://github.com/montcao/saint/issues/76).
4. Qualify the selected runtime in
   [#77](https://github.com/montcao/saint/issues/77). Synthetic tests do not
   establish native pane, isolation or interruption recovery acceptance.

Continue durable Rust lifecycle [#67](https://github.com/montcao/saint/issues/67),
herdr adapter [#68](https://github.com/montcao/saint/issues/68), paired packaging
[#69](https://github.com/montcao/saint/issues/69) and shared qualification
[#66](https://github.com/montcao/saint/issues/66). Keep existing sessions with
their current owner until a qualified handoff exists. The merged protocol
foundation is not evidence that native Rust lifecycle operations are ready.

## Other planned work

| Item | Why | Needs |
|---|---|---|
| Signed and notarized release binaries | A binary signed with a Developer ID is allowed through the macOS application firewall automatically when "Automatically allow downloaded signed software" is on, which is the default. Then neither setup nor a session has to ask for an administrator password to let the proxy accept connections from its guests (#22). Signing also lets macOS verify the prebuilt binary `scripts/plugin-build` installs, on top of the checksum it checks now. | An Apple Developer ID certificate, a release workflow that signs and notarizes `saint-darwin-arm64`, and a check that `ensureStableBinary`'s copy keeps its signature. |
