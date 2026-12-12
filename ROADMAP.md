# Coolship roadmap

Coolship connects a repository to a Coolify application. The everyday workflow is
`coolship deploy`, `coolship status`, `coolship logs`, `coolship open` and `coolship env pull`.
A linked project should need no extra flags for those tasks.

## Current focus

- [x] Show short guides for `coolship` and `coolship env`. Keep the full reference under `--help`.
- [x] Explain common terminal errors with a next action. Keep codes, documentation links and structured results available for diagnosis and automation.
- [x] Offer login during interactive project setup when there are no saved contexts. Submit a deployment only once.
- [ ] Finish the shorter [homepage walkthrough](https://github.com/joaomnuno/coolship/pull/149).
- [ ] Review the [v0.5 release preparation](https://github.com/joaomnuno/coolship/pull/144) against the final changes and verify the published artifacts after release.

## Next

- [ ] Help someone resume observation after Ctrl-C, timeout or `--no-wait` without submitting a second deployment. [#127](https://github.com/joaomnuno/coolship/issues/127)
- [ ] Infer an unambiguous Dockerfile port and explain the choice in the existing plan. [#128](https://github.com/joaomnuno/coolship/issues/128)
- [ ] Review the everyday commands on real projects. Prioritize recurring problems with setup, target selection and error recovery.

## Deferred ideas

Keep the experimental `ui` menu as it is. Revisit an extension only if it becomes useful.
Keep one browser command, `open`. Readiness probes and container commands are deferred.

The [keyring](docs/adr/0003-opt-in-os-keyring-for-tokens.md) and
[managed services](docs/adr/0004-declared-services-applied-explicitly.md) proposals
have no scheduled release. Local Docker orchestration, preview infrastructure,
rollbacks, promotions, MCP, new distribution channels and upstream integration
are also parked. Revisit a proposal when a recurring project workflow needs it.

## Completed work

See the [changelog](CHANGELOG.md) for what shipped in each release and the
[validation matrix](docs/beta-validation.md) for the scope of the checks.

## Milestone 0: architecture

- [x] Inspect Coolify CLI, Wrangler, and Coolify server source.
- [x] Document packages, dependency direction, project context, and compatibility constraints.
- [x] Commit and push the initial architecture and engineering brief.

## Milestone 1: working project workflows

- [x] Add a Go module, explicit dependency wiring, and repository development guidance.
- [x] Implement TOML configuration, bounded discovery, and safe binding writes.
- [x] Reuse Coolify CLI contexts and support explicit CI credentials.
- [x] Implement scoped resource resolution and a minimal cancellable HTTP adapter.
- [x] Implement interactive and noninteractive `link`.
- [x] Implement `status`, deployment observation, and runtime log following.
- [x] Verify CLI flows against a controlled HTTP server and document server compatibility limits.
- [x] Run tests, race detection, vet, build, and command smoke checks.
- [x] Update README and architecture to reflect implemented behavior; commit and push the milestone.

At this milestone `link`, `status`, `deploy`, and `logs` worked end to end against a controlled server only. Milestone 2 then verified them, and every later command, against a live Coolify instance, first 4.3.18, later 4.3.23, and the core suite again on 4.4.0 and 4.7.10; README and `ARCHITECTURE.md` section 10 record the supported baseline and its limits.

## Milestone 2: the rest of the brief, verified live

Every command from the brief is implemented and verified against a live Coolify instance — 4.3.18 at this milestone, re-verified on 4.3.23, with the core suite again on 4.4.0 and 4.7.10 — using a purpose-built public example repository and an isolated project on that instance.

- [x] Validate against a live Coolify instance and record a supported server baseline (established on 4.3.18, re-verified on 4.3.23, 4.4.0, and 4.7.10).
- [x] Fix what live validation found: log follow across snapshots without a final newline, interrupt reporting.
- [x] Stream build logs during deployment observation.
- [x] Add `open`, `unlink`, `config`, and `doctor`.
- [x] Add environment pull, diff, and push with explicit scope and secret handling.
- [x] Define and verify preview deployment support against server capabilities.
- [x] Add named monorepo targets and configuration migration rules.
- [x] Add local process execution for `dev` without a bespoke runtime.
- [x] Decide on shared packages with Coolify CLI (no shared package yet; the seam is documented in `ARCHITECTURE.md`).

## Milestone 3: the terminal experience (v0.4)

Settled on 2026-09-11; `CONTEXT.md` holds the vocabulary and ADR 0001 the library choice. v0.3 ships with the plain output it has; this milestone is what a developer sees when a terminal is attached. Piped output and JSON do not change.

This milestone shipped in v0.4.0 on 2026-09-16.

- [x] Adopt the Charm stack inside `internal/ui` only (ADR 0001).
- [x] `deploy`, `start`, `restart`, `preview`: a stage checklist keyed on Coolify's log markers, a spinner with elapsed time, the build log collapsed by default and printed in full on failure, and the application URL (or the Coolify deployment page) as the last line.
- [x] `--logs` and `--no-logs` for one run; then the preference; then the verbosity default (collapsed at normal, streamed at verbose and debug; the resolution lives in one place in `cmd`).
- [x] Selectors with arrow keys, type-to-filter, and Esc; normal mode shows names only, a UUID only to break a tie.
- [x] Verbosity: normal, `--verbose`, `--debug`, and `COOLSHIP_VERBOSITY` for CI; `-v` stays version (request lines and full exchanges on stderr).
- [x] Normal command output shows names only, and `--verbose` adds UUIDs (the rest of #18, tracked in #70; deployment timings above normal already print; the selectors item covers only the `link` and `init` choice).
- [x] Preferences at `~/.config/coolship/preferences.toml`; credentials stay in Coolify CLI's shared file (the file is read and shown by `config`; verbosity and build logs consume it, color not yet).
- [x] Help in five Cobra groups (Get started, Ship, Run, Configure, Maintain); every invocation stays flat.
- [x] `coolship ui`: a draft menu with the target, status, and last deployment above the verbs in the same groups (shipped as an experimental command; its keys and layout may change, and it may be removed).

## Beta CLI consistency

- [x] Scope unlink to the selected binding and preserve local settings and TOML formatting during relink. [#113](https://github.com/joaomnuno/coolship/issues/113) · [#114](https://github.com/joaomnuno/coolship/issues/114)
- [x] Record the proposed beta CLI contract, apply saved color preferences, show unlinked config, and make verified logins idempotent. [#111](https://github.com/joaomnuno/coolship/issues/111)
- [x] Make `--target` the canonical application selector and match target completion to command arguments. [#118](https://github.com/joaomnuno/coolship/issues/118)
- [x] Add `--no-input` and share the CLI’s confirmation rules. [#119](https://github.com/joaomnuno/coolship/issues/119)
- [x] Honor explicit deployment log visibility in every output mode and suppress optional progress with `--quiet`. [#120](https://github.com/joaomnuno/coolship/issues/120)
- [x] Add the JSON alias and preserve error details and partial results. [#121](https://github.com/joaomnuno/coolship/issues/121)
- [x] Support dotenv stdin and stdout without temporary secret files. [#122](https://github.com/joaomnuno/coolship/issues/122)
- [x] Add shared dry-run plans for the first five workflows. [#123](https://github.com/joaomnuno/coolship/issues/123)
- [x] Let users change servers at the `init` review and keep the rest of the plan. [#146](https://github.com/joaomnuno/coolship/issues/146)
- [x] Add offline context inspection and saved default selection. [#124](https://github.com/joaomnuno/coolship/issues/124)
- [x] Align command help, examples, and offline shell completion. [#125](https://github.com/joaomnuno/coolship/issues/125)
- [x] Verify the beta release matrix and write the migration guide. [#126](https://github.com/joaomnuno/coolship/issues/126) · [Validation](docs/beta-validation.md) · [Migration guide](docs/content/docs/guides/beta-migration.mdx)

## Additional completed workflows

- [x] `init`: create a Coolify application from a repository's remote and link it — public repositories, and private ones through a GitHub App or a deploy key, including generating the key (all three verified live on 4.3.18; the public path re-verified on 4.3.23), with every build pack Coolify offers: Railpack, Nixpacks, static, Dockerfile, and Compose with per-service domains.
- [x] Lifecycle and history: `stop`, `start`, `restart`, `deployments`, and `cancel`, with `status` showing the last deployment (verified live on 4.3.18 and again on 4.3.23).
- [x] `delete`: remove the linked application, the inverse of `init`, after a confirmation that names its status and URLs, keeping the local binding unless `--unlink` says otherwise (verified live on 4.3.23, creating an application with `init` and deleting it again). Deleting a project, an environment, or a server stays out of scope.
- [x] Report upstream: the preview twin of a shown-once variable is returned in clear on 4.3.18 (reported privately to Coolify on 2026-09-10, per their security policy).
- [x] Add `logs --service NAME` for Docker Compose service selection on Coolify 4.4.0+, preserving selection during follow and retries and refusing older servers that ignore it (verified live on 4.4.0 for three services, missing-service refusal, follow polling, and cancellation; controlled-server tests cover retries and new-line delivery).
