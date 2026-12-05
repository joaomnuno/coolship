# Beta release checklist

This is the handoff from the [beta behavior matrix](beta-validation.md) to a
release that a new user can install. No beta tag is expected until the release
is reviewed and explicitly approved.

## Before publishing

- [ ] Pick the exact reviewed commit and a SemVer pre-release tag with a suffix.
  Check CI, both docs image smokes, and the [migration guide](content/docs/guides/beta-migration.mdx).
  The release workflow takes pre-release notes from **Unreleased** if there is
  no matching section; do not promote the beta to GitHub's Latest release.
- [ ] Confirm the release notes call out target-scoped unlink, explicit
  target selection, dry-run, noninteractive output, and dotenv streams.
  Document only what the selected commit supports.
- [ ] Verify which commit Coolify will deploy for the public docs. The docs
  Actions workflow builds and tests the images; it does not deploy the site.

## When the tag has been approved and published

- [ ] On GitHub Releases, verify the release is marked pre-release and that the
  expected platform archives and `checksums.txt` are present. Confirm the
  unpinned installer still resolves the latest stable release.
- [ ] On a clean machine or temporary Linux/macOS test user, download the
  installer from its reviewed source. Pass `--version` with the exact published
  tag and `--dir` with an empty test directory. Confirm checksum verification,
  the installed executable's `--version`, `--help`, and shell completion.
  Test the other supported platform/architecture combinations before claiming
  their installed binaries were verified.
- [ ] With no saved Coolify context, follow only the quickstart: log in, link a
  disposable app, deploy, read runtime logs, and inspect its status. Record
  the binary version, Coolify version, and any step that required undocumented
  help. Do not use a production app or include tokens in the record. The current
  4.7.10 evidence is scoped to the core workflow; private-repo init, a real
  preview, and an actual cancellation need separate evidence on that version.
- [ ] Redeploy the docs to the intended commit in Coolify. Run the existing
  read-only route check against the public origin:

  ```sh
  docs/scripts/smoke.sh https://coolship.itrocas.com
  ```

  Confirm the homepage, migration guide, context reference, Markdown routes,
  and install redirect. The public install button remains the stable channel.
  Share the named pre-release link and migration guide with the beta users.
