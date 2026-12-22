# Changelog

All notable changes to this project are documented here.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- `releases` on an SFTP target: files are mirrored to `<path>/source`, each push copies it to `releases/<id>`, links `shared/`, runs `hooks.remote.after` inside the new release, switches `current` atomically, runs `hooks.remote.activated`, prunes, smoke-tests (`checks`) and rolls back on failure. `<path>/deploys.log` records deploys and rollbacks.
- `releases.env`: every push compares the key names of `shared/.env` with a template and stops on a mismatch; `push --send-env` rebuilds it from the template and the local `.env`, shows the key names, asks, and keeps a backup.
- `git` on a target: publish the current commit (`git archive`) plus `include`d build artifacts; refuses a dirty tree and, with `git.branch`, another branch (`--any-branch` overrides).
- `hooks.local.test` (skipped by `push --skip-tests`) and `hooks.remote.activated`, `rollback`, `undo`.
- Commands `rollback` (`--undo`), `status` and `setup`.

## [0.2.0-beta.3] - 2026-12-18

### Fixed

- `hooks.remote.before` failed on every first deploy: the command runs as `cd <path> || exit 1; ...` and `path` did not exist yet. `push` now creates `path` before the first remote hook (`plan` and `--dry-run` still create nothing).

## [0.2.0-beta.2] - 2026-12-18

### Added

- `port` accepts a text with `${VAR}` (for example `"port": "${DEPLOY_SSH_PORT}"`); the expanded value must be a whole number from 1 to 65535, otherwise using the target is a configuration error that names the field. A number still works as before; a plain text such as `"22"` is refused. A `${VAR}` in `port` makes the config sensitive, like any other target field.

## [0.2.0-beta.1] - 2026-12-18

Pre-release: install it as shown in the README, [Beta releases](README.md#beta-releases).

### Added

- `hooks` on a target: `local.before`, `local.after`, `remote.before` and `remote.after` command lists (`remote` on SFTP only). `plan` lists them and runs none; `push` shows them in the confirmation question. `push --no-hooks` skips them. An empty plan with remote hooks or `local.after` still runs them (unless `--no-hooks`).
- `files` on a target: send a local file outside `source` (for example the production `.env`) to a path on the destination, with mode `600`, never deleted (not even with `--mirror`) and never shown in the output.
- `${VAR}` expansion of environment variables in the text fields of `deployer.json`; an undefined variable is a configuration error. `validate --target <name>` also requires that target's variables.
- `--json`: `plan.files`, `plan.hooks` and `result.hooks` (always a list). Output of hook commands keeps the last 64 KiB, with expanded `${VAR}` values replaced by `***`.
- `deploys.log` lines carry `hooks` and `hooks_ok`; `ok` also requires `hooks_ok`.
- Example config `docs/examples/node-hooks.json`, and a rule in the agent guide: read `plan.hooks` before `push`, never add hooks or `files` unasked.
- `deployer trust [-c file] [--json]`: records trust in the current `deployer.json`. `plan` and `push` ask `Confiar neste deployer.json? [s/N]` first when the config is sensitive (hooks, `files`, `${VAR}` in `source` or target fields, `password_env`, `source` outside the config folder, or any `local` target); without a terminal or with `--json` they fail with exit 2. Trust is stored per path with the sha256 of the file in `trust.json` in the state folder. Every `local` target asks for trust once. See `docs/design-trust.md`.

### Changed

- Configs that use hooks, `files`, `${VAR}`, `password_env` or paths outside the config folder now ask for trust once (and again after each edit); CI must run `deployer trust` before `push`. `--yes` does not replace trust.
- `config.Load` rejects duplicate JSON keys at any level (configuration error, exit 2). This affects every command, `validate` included.

### Notes

- Downgrading to v0.1.0 after using `files` is unsafe: v0.1.0 ignores the `files` flag in the manifest, so any `push` with v0.1.0 deletes those destinations (with or without `--mirror`).
- Target fields now expand `${VAR}`, and `$$` is the escape for a literal `$`. A target `exclude` such as `*.$$$` now means `*.$$` (the root `exclude` is not expanded).

## [0.1.0] - 2026-12-18

### Added

- `deployer init`, `validate`, `plan`, `push`, `explain` and `version` commands.
- SFTP, FTP/FTPS (explicit, implicit, none) and local folder targets.
- Incremental deploys driven by a manifest kept outside the project, with drift detection, a lock, and deletion only of files `deployer` uploaded (`push --mirror` to also delete foreign files).
- Gitignore-style `exclude`, and unix permissions through `permissions` rules and the `laravel` preset.
- `--json` output (format 1) and stable exit codes.
- Update notice, off with `DEPLOYER_NO_UPDATE_CHECK=1`.
- `deployer skill install` and `deployer skill show`: a usage guide for coding agents.
- JSON Schema for `deployer.json`, and example configs for Laravel, Node and static sites.
- Multi-platform release archives (Windows, Linux, macOS; amd64 and arm64) with `checksums.txt`.
- Documentation: README, config reference and `--json` reference.
- `validate` also compiles the `exclude` patterns and permission rules of every target.
- Orphan `*.deployer-tmp` files left on the destination by an interrupted push are reported and deleted by the next push, with or without `--mirror`.
- Gitignore details in `exclude`: `#` comments, trailing-space trimming and a bare `**`.
- Safety checks: a `local` target that equals, contains or is inside `source` is a configuration error; the config file given with `-c` is never uploaded; a rename that only changes letter case never deletes the uploaded file; the state of a target is keyed by type, host, port, path and user.
- An unreadable newest manifest is a warning, and the plan falls back to a first deploy.
- The release `SKILL.md` carries the release version.

[0.2.0-beta.3]: https://github.com/BrendownFerreira/deployer/releases/tag/v0.2.0-beta.3
[0.2.0-beta.2]: https://github.com/BrendownFerreira/deployer/releases/tag/v0.2.0-beta.2
[0.2.0-beta.1]: https://github.com/BrendownFerreira/deployer/releases/tag/v0.2.0-beta.1
[0.1.0]: https://github.com/BrendownFerreira/deployer/releases/tag/v0.1.0
