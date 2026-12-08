# Coolship v0.5.0 release checklist

Ship v0.5.0 as the normal latest release. No opt-in channel or beta tag is
needed. The [behavior matrix](beta-validation.md) records the current
verification; it is not a test of the published binary.

## Before publishing

- [ ] Review the release PR, CI, both docs image smokes, and the
  [upgrade guide](content/docs/guides/beta-migration.mdx). Adjust the
  changelog date if publishing on a different day.
- [ ] Run `make check` for the same checks as CI. Run `make build` and inspect
  `bin/coolship --version` for the local Git build stamp.
- [ ] Run `scripts/release-notes v0.5.0` and confirm the notes include the
  beta CLI changes and the new Make commands. Keyring and managed services
  are planned for a later release.
- [ ] Merge the approved PR, then create and push the annotated `v0.5.0` tag
  on the reviewed release commit. The Release workflow publishes the tagged
  sources; do not mark the release as a pre-release.

## Verify the published release and docs

- [ ] Confirm GitHub Releases shows v0.5.0 as Latest, with platform archives
  and `checksums.txt`. On a clean Linux/macOS test user, run the standard
  installer into an empty test directory and verify it resolves v0.5.0 by
  default. Check `coolship --version`, help, and shell completion.
- [ ] With no saved Coolify context, follow the quickstart on a disposable
  app: log in, link, deploy, inspect status, and read runtime logs. The
  recorded 4.7.10 smoke covers the core workflow, not private-repo init,
  a live preview, or actual cancellation on that version.
- [ ] After the release is available, check the Coolify docs deployment is
  on the intended commit. Redeploy if necessary, then run
  `docs/scripts/smoke.sh https://coolship.itrocas.com`. Verify the v0.5.0
  badge, migration and context routes, Markdown output, and install link.
  Docs CI builds and tests the images; it does not deploy the site.
