# Beta CLI release validation

This matrix covers the core consistency milestone in [#111](https://github.com/joaomnuno/coolship/issues/111) and its release gate in [#126](https://github.com/joaomnuno/coolship/issues/126). The tests use the real Cobra tree, temporary files, injected terminal and pipe streams, and controlled HTTP servers. Use the [v0.5 release checklist](beta-release-checklist.md) for the tagged binary and deployed docs.

| Scenario | Verified behavior | Test evidence |
| --- | --- | --- |
| Single binding, monorepo root, and app root | A single target resolves automatically. A monorepo root without a unique match returns exit 2. The app directory supplies the target, and explicit `--target` takes precedence. | `TestBetaSelectorsAndScopedEdits`, `TestMonorepoTargetsAgainstTheServer` |
| Saved context, explicit context and environment, and CI credentials | Separate saved contexts resolve on their selected instance. An explicit environment selects the application in that environment. The CI credential pair overrides the binding context. Context inspection shows the effective selection and saved default separately. | `TestBetaSelectorsAndScopedEdits`, `TestContextCommandsStayOfflineAndPreserveSharedCredentials`, `TestContextMissingStoreAndEnvironmentCredentials` |
| Prompting and approval | Terminal confirmations use stderr. `--no-input` suppresses prompts and preserves requested JSON. Missing approval returns exit 2. `--yes` authorizes the chosen scope. | `TestBetaSelectorsAndScopedEdits`, `TestNoInputDisablesPromptsWithoutChangingJSON`, `TestInitConfirmsOnlyInteractively`, `TestUnlinkPromptListsEveryTargetItRemoves` |
| Relink and unlink | Relink preserves the selected app's root and dev command. Sibling TOML, shared comments, and credential bytes survive both edits. Concurrent edits are refused. | `TestBetaSelectorsAndScopedEdits`, `TestWriteNeverClobbersConcurrentCreationOrEdits`, `TestConcurrentCreatorsPublishOnlyOneCompleteBinding` |
| Dry-run and dotenv streams | All five supported dry-runs preserve local state and send no server mutations, including with `--yes`. Dotenv stdin and stdout use the requested stream. JSON plans and push results omit secret values. | `TestDryRunPlansWithoutRemoteOrLocalWrites`, `TestEnvStdioAgainstTheServer`, `TestBetaSelectorsAndScopedEdits` |
| Human and JSON deployment output on terminals and pipes | Explicit build-log flags control stderr across stream types. Quiet suppresses optional progress. A server failure with hidden live logs keeps its bounded excerpt. | `TestBetaDeploymentOutputAndExitMatrix`, `TestStageEventsPrintPlainlyOffATerminal`, `TestQuietAndExplicitLogControls` |
| Success, failed build, timeout, and cancellation | Exit 0 on success, 1 for server failure or observation timeout, and 130 on cancellation. Structured failures preserve their cause and known deployment state. Each attempt submits once. | `TestBetaDeploymentOutputAndExitMatrix`, `TestDeploymentJSONFailureKeepsTheCauseAndPartialResult` |
| NDJSON, diff drift, and local child exit | Runtime log lines are JSON events, and failures end the stream with an error event. Diff drift is exit 1 with a normal diff result. Human `dev` passes arguments after `--` and propagates the child's exit. Coolship JSON flags return exit 2 before the child starts. | `TestBetaStreamAndDevExitContracts`, `TestLogsJSONEndsWithAnErrorEvent` |
| Help, completion, suggested follow-ups, and menu | Help and completion stay offline with leading flags and malformed preferences. Target and deployment-ID completion follow the same grammar as execution. Follow-up deploy retains its target. Menu verbs carry the applicable flags and required values. | `TestReleasedBuildKeepsHelpAndCompletionOffline`, `TestTargetCompletionFollowsCommandArguments`, `TestInitAsksToDeployAndDeploysTheSameTarget`, `TestMenuAsksForEveryRequiredArgument`, `TestMenuRunsTheChosenVerbWithTheSameGlobalFlags` |

## Local checks

Run from the repository root with the documented tooling.

```bash
./scripts/go test ./...
./scripts/go test -race ./...
./scripts/go vet ./...
./scripts/go build ./...
git ls-files -z -- '*.go' | xargs -0 gofmt -l
```

The Go checks passed on Go 1.26.11. ShellCheck 0.11.0 passed with the script selection and `SC1007` exception in [CI](../.github/workflows/ci.yml). The installer suite passed 107 checks. The docs type check, production vinext build, and route smoke passed on Node 24.12.0. The migration and context pages each returned HTML and Markdown.

## Live baseline

The recorded live smoke on 2026-12-04 passed 21 of 21 steps against Coolify **4.7.10** on the isolated `coolship-example` project, environment `production`, application `coolship-example`. This was the baseline verification. The beta-specific cases above ran against controlled fixtures. The live script covers the normal linked-application workflow and the refusal paths for preview and cancel. It leaves login, logout, init, delete, private-source setup, actual preview deployment, and cancellation of a running deployment outside its scope. The [server verification notes](../ARCHITECTURE.md#supported-server-baseline) record the scope of earlier checks.
