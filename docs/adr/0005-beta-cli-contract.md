---
status: proposed
---

# Beta CLI contract

This contract defines the intended behavior for the beta consistency milestone. The command reference describes the current release. Issues [#112–#126](https://github.com/joaomnuno/coolship/issues/111) track adoption and verification.

## Command capabilities

An ordinary result uses human text or one JSON document. Progress and diagnostics use stderr. Offline commands can read local files; the help, version, and completion routes do not need credentials or release checks. `--dry-run` applies only where listed.

| Command | Scope and selectors | Confirmation | Dry-run | Stdout or file input |
| --- | --- | --- | --- | --- |
| `init` | New application in the chosen context, project, and environment. `--target` names the binding. | Creation plan. `--deploy` requests deployment explicitly. | Yes | Ordinary result |
| `link` | Existing application in the chosen context, project, and environment. `--target` names the binding. | Changed binding or form conversion. `--replace` is the existing explicit authorization. | Yes | Ordinary result |
| `unlink` | Local binding selected by `--target` or directory. `--all` selects all bindings. | Removal plan | Yes | Ordinary result |
| `deploy`, `preview`, `start` | One bound application. Preview also requires a PR ID or an unambiguous supported default. | Invocation requests the action. | — | Ordinary result, optional observation logs on stderr |
| `restart`, `stop` | One bound application | Keep confirmation for the lifecycle action. | — | Ordinary result, optional restart observation logs on stderr |
| `cancel` | One bound application and an explicitly named deployment or the sole active deployment | Confirm the identified deployment. | — | Ordinary result |
| `deployments`, `status`, `domain` | Read one bound application | — | — | Ordinary result |
| `logs` | One bound application and optionally a Compose service | — | — | Log lines or NDJSON |
| `open` | One bound application's public URL or dashboard | Invocation requests opening it. | — | Ordinary result |
| `delete` | One bound application, optionally removing its local binding | Deletion plan | — | Ordinary result |
| `env pull`, `env diff` | One bound application and variable scope | — | — | Dotenv file or ordinary result. `--file -` writes dotenv to stdout for pull or reads stdin for diff. |
| `env push` | One bound application and variable scope | Show upserts and any explicitly enabled pruning. | Yes | Ordinary result. `--file -` reads dotenv from stdin. |
| `domain set` | One bound application and, where required, a Compose service | Domain change plan | Yes | Ordinary result |
| `dev` | One bound application, with the local child running in its configured root | Invocation starts the child. | — | Child stdin, stdout, stderr, and exit status |
| `config`, `config show` | Local preferences and binding or credential provenance if available | Form save is explicit. | — | Ordinary result |
| `config get`, `config set` | Local preference key | `set` explicitly requests a write. | — | Value or ordinary write result |
| `context list`, `context current`, `context use NAME` | Inspect saved and effective context metadata or update the saved default locally. | `use` takes an exact saved name. | — | Human or JSON without tokens. |
| `login`, `logout` | Named context in the local credential store. Login verifies with Coolify. | Existing login replacement remains explicit. Logout explicitly names the context. | — | Ordinary result. `login --token-stdin` reads the token or the form reads it unechoed. |
| `context list`, `context current`, `context use` | Saved and effective context metadata | `use NAME` explicitly selects the saved default. | — | Ordinary result |
| `doctor` | Local project and credentials, plus read-only server checks | — | — | Ordinary result with check details |
| `alias` | Alias beside the executable | Invocation states the requested name and operation. | — | Existing command-specific output |
| `ui` | Interactive menu using the same command paths and flags | Each invoked command owns its confirmation. | — | Terminal UI |
| help, version, completion | Offline command tree. Completion can read target and context names locally. | — | — | Help, version, completion script, or candidate names |

## Selection and prompts

- Use `-t` or `--target` for an application binding, `--context` for a saved instance, and `-e` or `--environment` for the remote environment when the command supports it. The explicit target wins. Directory selection uses the deepest containing app root. A tie or missing match requires an explicit name. Reject explicit selectors the command cannot honor.
- Keep existing unambiguous positional target shortcuts. Use `cancel DEPLOYMENT_ID -t api` when an ID is supplied. `cancel -t api` selects the sole active deployment when there is exactly one. Keep the existing two-argument cancel shortcut where its interpretation stays unambiguous. Completion follows the positional grammar and stays offline, as established in [#100](https://github.com/joaomnuno/coolship/issues/100).
- `--no-input` disables pickers, forms, confirmations, fix offers, and follow-up questions. Missing input reports the needed flag. `--yes` authorizes the command's confirmed action and is valid with `--no-input`. It leaves target selection, pruning, edit-conflict checks, and optional follow-up deployment subject to their own rules.
- Confirmation defaults to no. Invalid answers prompt again, and a negative answer or EOF cancels. Ctrl-C interrupts. Keep `dev` child interaction independent from Coolship's prompt policy.
- Reject target selection alongside `unlink --all`, dry-run on commands absent from the matrix, and contradictory explicit output formats. Preserve resource scope in help, generated follow-up commands, and menu invocations.

## Output and file input

- `--json` is an alias for `--format json`. Ordinary successes produce one result. Ordinary failures produce one document containing `error` and an optional `result` for safe partial data. `error` preserves the existing code, message, hint, and docs URL fields where available. Deployment failures preserve the exact UUID, last status, and URL when known. JSON stays on stdout even when progress is displayed on stderr.
- `logs` retains its existing NDJSON events and adds a final error event on stream failure. `dev` rejects JSON before credential lookup or subprocess execution. The child retains its existing process exit semantics. `doctor` keeps its check details on failure, and `env diff --exit-code` keeps its result and drift exit status when comparison succeeds with differences.
- Explicit `--logs` and `--no-logs` take effect on every stream configuration for deploy, preview, start, restart, and `init --deploy`. Live observation logs go to stderr. `--no-logs` suppresses the live stream and can include a bounded failure excerpt on stderr. `--quiet` suppresses optional progress, hints, and update notices. Requested logs, errors, material warnings, results, and explicitly requested diagnostic verbosity remain visible.
- `env pull --file -` writes dotenv, which can include secrets, to stdout. Reject JSON on that route. `env diff --file -` and `env push --file -` read the injected input once. Stdin push requires `--yes` unless dry-run and refuses `--prune`. `login --token-stdin` continues to read the token from stdin, and diagnostics never include it.
- `--dry-run` builds the same typed plan as normal execution. It may read Coolify to validate the plan, and creates no local files, server resources, or deployment, opens no browser, and writes no update state. A plan describes proposed resource creation and masks secret values. `--yes` leaves the dry-run read-only.

## Compatibility and implementation

- Keep the five task groups and `-v` for version from [ADR 0002](0002-follow-peer-deploy-clis-for-conventions.md). Place short, runnable examples before detailed command behavior.
- #16 originally kept pipe and JSON log behavior outside the scope of the explicit log switch. In beta, explicit log flags apply across streams. #18 and #70 established stderr diagnostics, compact human labels, and UUIDs in JSON regardless of verbosity. Keep those guarantees and document the new JSON failure document, including its partial result, in the migration guide. The beta contract can evolve with a minor release and a changelog entry. [#16](https://github.com/joaomnuno/coolship/issues/16) · [#18](https://github.com/joaomnuno/coolship/issues/18) · [#70](https://github.com/joaomnuno/coolship/issues/70)
- Declare target, prompt, and output capabilities alongside existing Cobra constructors. Reuse those declarations for validation, completion, help, and the menu where the same capability applies. Keep workflow planning in service, project edits in project, and prompt policy in the command and UI layers.
- Context listing and inspection are offline and token-free. `context use` requires the documented credentials-file exception for changing only the default marker through `internal/auth`. Preserve other fields, permissions, and bytes on no-op.
- Verify the rules through the real command tree with the matrix in [#126](https://github.com/joaomnuno/coolship/issues/126), including TTYs, pipes, CI, an injected transport, and concurrent edit and deployment cases.
