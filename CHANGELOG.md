# Changelog

All notable changes to this project are documented here.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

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

[0.1.0]: https://github.com/BrendownFerreira/deployer/releases/tag/v0.1.0
