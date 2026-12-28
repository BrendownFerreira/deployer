# Changelog

All notable changes to this project are documented here.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.3.0-beta.3] - 2026-12-28

### Added

- Several projects in one `deployer.json`, with `projects`: each one has its folder, rules and commands, and `deployer push` sends them all with one question. `deployer push site api` and `--target` choose which. Configs without `projects` work as before; v0.3.0-beta.2 and earlier refuse a config that has it (exit 2). See [Several projects](docs/projects.md).
- With `projects`, `deployer pull <project>` brings files into the folder of that project, and `deployer explain <path> --project <name>` shows its rules. See [Bring files back and explain a path](docs/projects.md#bring-files-back-and-explain-a-path).
- In a project, `send_as` with `"if_exists": "keep"` sends a file only when the server does not have it yet.
- In a project, `folders` creates folders on the server with the permission you choose, even when they are in `exclude`. See [Create folders on the server](docs/projects.md#create-folders-on-the-server).
- In a project, `symlinks` creates links on the server, such as `public_html` to `public`. `if_exists` says what to do with a real folder in the way: keep it, rename it or delete it. Not on FTP. See [Create links on the server](docs/projects.md#create-links-on-the-server).
- In a project, `permissions.owner` sets the user and group of what is sent and of `folders`. Names are checked before anything is sent. Not on FTP. See [Owner and group](docs/permissions.md#owner-and-group).
- New ways to give a password or the passphrase of a key: as text in the config (`password`, `passphrase`) or in a file (`password_file`, `passphrase_file`). `password_env` and `passphrase_env` still work. Two ways for the same one is an error. See [Passwords and passphrases](docs/targets.md#passwords-and-passphrases).
- `skill install` in a terminal asks where to install (user or project) and for which agents: Claude Code, Codex, Gemini CLI, Cursor, Copilot, OpenCode, Devin and Antigravity. In a project it also adds a short reference to `CLAUDE.md`, `AGENTS.md` and others that exist. New options: `--global`, `--agent`, `-y` and `--no-reference`. Without a terminal and without options it works as before. See [Coding agents](docs/coding-agents.md).
- `deployer skill update` rewrites the guide where it is already installed. The warning about an old guide now looks at every agent folder and suggests it.
- `key_file`, the new name of `key`. A relative path starts from the folder of `deployer.json`. `key` still works as before.
- The key, password and passphrase files named in the config are never sent, even when they are inside the project. If the path of one of them uses a variable that is not set and the file may be inside what you send, the push is refused; for `key` in a config without `projects`, it only warns.
- A new example, [multi-project.json](docs/examples/multi-project.json): an API, a site, its test copy and the docs.

### Changed

- `deployer init` now writes a config with `projects`: one project and one SFTP target, with example values and no `env_file`, `${VAR}` or password. `deployer validate` accepts it as it is.
- The examples use `projects`, with `send_as` and `symlinks` in place of `files` and `ln` commands. Those with two targets have one project per target, with the same name, so `deployer push prod` works as before; `deployer push` alone sends both.
- [static.json](docs/examples/static.json) and [node-hooks.json](docs/examples/node-hooks.json) now keep every `.env` file of your computer out. If you started from them, add `".env"` and `".env.*"` to `exclude`.
- `deployer help` shows the commands with projects first.

### Fixed

- `push --mirror` no longer deletes the history that another target of the same config keeps inside the destination, in a `state_dir`.
- A password or passphrase with more than one line is now hidden in the output line by line too, not only as a whole.
- `pull` refuses a destination that holds the config file, as when `deployer.json` is a link to a file inside `to`: a file from the server could overwrite it.

## [0.3.0-beta.2] - 2026-12-26

### Added

- `env_file`, optional, at the top of `deployer.json`: a file with `NAME=value` lines that gives values to `${NAME}`, `password_env` and `passphrase_env`, so you do not have to set them in each terminal. A variable set in the terminal wins. The file is never sent, and a change in it asks for trust again. v0.3.0-beta.1 and earlier refuse a config that has it (exit 2).
- `plan` and `push` show a progress line on the terminal: what is being read from the server, and the percentage sent. Not with `--json`, nor when the output is not a terminal.
- `concurrency` also sets how many folders of an SFTP server are read at the same time, which is most of the time of a push with few changes: 321 folders over a 30 ms network went from 40 s to 5 s with the default of 8.
- `deployer init` and the examples now have `"env_file": ".env"`, and `concurrency` in the SFTP targets.
- Example for [Laravel on shared hosting with SSH](docs/examples/laravel-shared-hosting.json): `public_html` as a link, and Composer on the server.
- `-y`, short for `--yes`, in `push` and `pull`.

### Fixed

- The output of a hook showed the color codes of the program as text, such as `\x1b[33m`, and tabs as `\x09`. The codes are now removed, also from `output` in `--json`, and tabs are kept. A progress bar is written one step per line.
- A push that died, for example because its terminal was closed, blocked the target for 30 minutes. When it ran on the same computer, the next push now takes over after 3 minutes.
- A push that cannot remove its lock at the end, because the connection dropped, now says so.
- After Ctrl-C at a question, `erro: cancelado` came on the same line as the question.

## [0.3.0-beta.1] - 2026-12-26

### Added

- `deployer --version` and `deployer -v` print the version, like `deployer version`.
- `deployer <command> --help` and `deployer help <command>` show the usage, options and examples of one command.
- `deployer pull <target>`: brings backups, logs and uploads back from the server, as declared in the new `pull` block of the target, only what changed, without overwriting a file edited here.
- Each `pull` source can have its own `hooks` (before and after), such as making a database dump and removing it; the `after` ones run only when everything arrived whole.
- `pull` refuses to bring into `source` what a `push` would send back, and prints the `exclude` line to add.
- A config with a key this version does not know now says to check the spelling or update `deployer`, with the releases link, and shows the update notice. `validate` does it too.
- `plan --json` and `validate --json` recommend the agent skill when it is not installed (not in CI).

### Changed

- The documentation was reorganised: the README is a short introduction, and each subject has its own guide in [docs](docs/README.md).
- The help was rewritten: commands in groups, aligned options, exit codes. A usage error is now one short message that says where the help is, instead of the whole help, and `<command> --help` goes to stdout.
- `deployer version` prints the version with a `v` (`deployer v0.3.0`) and marks a build made between releases with `(versão de desenvolvimento)`. The `version` field of `--json` has no `v`, as before.
- `version --check` on a binary without a version shows the latest release instead of failing to compare.
- `push` and `plan` ignore `deployer`'s own temporary files (`<name>.<hex>.deployer-tmp`) found in `source`.
- `plan` and `push` warn when a folder of `source` is a link on the destination: nothing below it is sent. The text plan no longer lists that folder under "Divergências (... serão sobrescritos)"; the `--json` fields are the same.
- A `deployer.json` with `pull` is refused by v0.2.0 and earlier, also on `push` (exit 2): update `deployer` wherever the file is used.

### Removed

- macOS: there are no more macOS binaries in the releases, and the tests no longer run there. The last version with them is v0.2.0. Windows and Linux are the supported systems.

### Fixed

- The Laravel example, and the file `deployer init` creates, sent the whole project to `public_html`, where the web server would publish it, `.env.production` included. If you started from them, check your `path`: only the project's `public/` folder may be public.
- The same example and `init` sent files that belong to the server: a local SQLite database, which would replace the one in production, uploads in `storage/app`, the Composer passwords in `auth.json`, the OAuth keys in `storage` and the cache in `bootstrap/cache`. If you started from them, copy the new lines of [laravel.json](docs/examples/laravel.json) to your `exclude`.
- A file changed on the server **and** in your project was uploaded with no warning that the server's version would be lost. The plan now lists it under `Divergências` (`drift` in `--json`).
- A `remote` hook in an FTP or local target was refused with `false schema`. The message now says that it needs SFTP. The errors about `permissions` and `exclude` are now in Portuguese, like the others.
- The release packages did not carry the licenses of the libraries inside the binary. They now have `THIRD_PARTY_NOTICES.txt`.
- When the `source` folder did not exist yet, as before the first build, the config was treated as reading from outside the project and asked for trust, and then failed with a system error. The message now says that the folder does not exist.
- `explain --target` said that a file sent by `files` was excluded, with mode `0644`. It now says `enviado por files`, with the mode it really gets.
- The error for a `deployer.json` that does not match the schema came as one long line with `\x0a` in place of the line breaks, in a different order on each run. It now has one problem per line, in a fixed order. When several files of `source` cannot be read, their errors are separated by `; `.
- `deployer version` showed `dev` when installed with `go install`. It now shows the installed version, so `version --check`, the update notice and the skill version work there too.
- A `port` written with an exponent or a decimal zero (`22e2`, `22.0`) was ignored and the default port was used. `keep` and `concurrency` written that way, which the schema accepts, were refused with an internal error.
- `plan` told you to use `push --force-unlock` for an abandoned lock. It is not needed: the next push takes over by itself.
- `skill <unknown> --json` wrote no JSON object.
- `validate` without `--target` called a config valid when a `local` target overlapped `source` and one of its variables was not set.
- On Windows, a `local` target whose destination has a file with a name ending in a dot or a space (`dump.`): `push --mirror` deleted the neighbour without it (`dump`) instead. Writing to or deleting such a name now fails, for that file only; a `path` or `state_dir` written that way makes the whole push fail.
- `push --mirror` with `state_dir` below a folder that is a link on the destination deleted the link and lost the state. The link is now kept.

### Security

- Names with bytes that are not valid UTF-8 are escaped before reaching the terminal.
- A hostile server can no longer exhaust memory with an endless lock file (read up to 64 KiB) or with folders that repeat forever (a relative path over 4096 bytes in a listing is an error, and names no file can have, such as an empty one, are skipped).
- `files` no longer writes through a linked folder on the destination, which could put a secret outside the target's `path`: `plan` and `push` stop with exit 1 and name the folder. If you link such a folder on purpose, point `files` at a real one.
- The trust summary shows where each `sftp` and `ftp` target it lists goes (user, host, port and path), as written in the config. A target with nothing that needs trust is not listed.
- On an FTP server that refuses permissions, `push` names each `files` entry left without its mode (`600` by default), instead of only the general warning. A file that is sent again without its mode is no longer recorded with the old one, so the next push tries again.
- On Windows, a `local` target no longer writes through a junction that takes the place of a source folder: it is now treated like a symlink. The files of that folder are no longer sent, and `plan` and `push` say so in a warning: point the target at the real folder, or delete the link.

## [0.2.0] - 2026-12-22

Same code as v0.2.0-beta.5. This is what changed since v0.1.0; the beta sections below have the details.

### Before you upgrade from v0.1.0

- A config with `hooks`, `files`, `${VAR}`, `password_env`, a `source` outside its folder or a `local` target asks for trust once, and again after each edit. In CI, run `deployer trust` before `push`; `--yes` does not replace it.
- A repeated JSON key in `deployer.json` is now an error.
- Target fields expand `${VAR}`; write `$$` for a literal `$`.
- A push that would delete files because the source is empty is refused; `push --allow-empty` accepts it.
- Do not go back to v0.1.0 after using `files`: it would delete those files on the destination.

### Added

- `hooks`: commands before and after the upload, on your machine and, on SFTP, on the server. `push --no-hooks` skips them.
- `files`: sends a file from outside `source`, such as the production `.env`, with mode `600`.
- `${VAR}` in the text fields of `deployer.json`, and in `port`.
- `deployer trust`: a config that can run commands or read other files must be trusted before `plan` or `push`.
- SFTP reconnects when the connection drops or freezes, and the push continues.
- `push --allow-empty` and `push --force-delete`.

### Fixed

- A `source` that is a link, or that is empty, could make a push delete the whole site.
- Old files are deleted only when every upload succeeded.
- Two pushes could run at once on the same target, and a push longer than 30 minutes could lose its lock. On FTP, which cannot create a file exclusively, the lock is only written and checked again.
- A frozen server hung the push forever, and Ctrl-C at a question left the lock behind.

### Security

- Nothing on another machine is contacted before the config is trusted, and secrets that contain one another are fully hidden in the output.
- Binaries are built with Go 1.27.5, which fixes four standard library vulnerabilities reachable from `deployer`.

## [0.2.0-beta.5] - 2026-12-22

A push survives a dropped or frozen connection, and two pushes can no longer hold the same lock.

### Added

- SFTP: a connection that drops during `plan` or `push` is reopened for up to one minute and the interrupted operation continues; a file cut in the middle is sent again from the start. The server key is checked again on every reconnection, a refused login is not retried, and a warning says it happened. A remote hook command is never run twice: if the connection drops while it runs, the push fails.

### Fixed

- A server that stopped answering hung the push forever. An SFTP connection to a server that stopped answering is now closed and reopened, in under 2 minutes (a long, silent hook does not count: the server still answers keepalives). An FTP read or write stuck for 2 minutes fails, and if no connection to the server works any more, the remaining files fail at once.
- Two pushes started at the same moment could both hold the lock. The lock file is now created exclusively on `sftp` and `local` targets.
- A push longer than 30 minutes, including one waiting at the confirmation prompt, could have its lock taken as abandoned. The lock is now renewed every minute.
- A push whose lock was taken with `--force-unlock` kept uploading over the other push. It now stops within about a minute, exits 1 and does not write its manifest: the lock is read again right before the state is saved.
- Ctrl-C at a confirmation prompt did nothing until the second press, which left the lock behind. It now cancels at once, and `SIGTERM` or a closed terminal also ends the push cleanly and releases the lock.
- SFTP: a connection that dropped at the exact moment a folder was being listed could make the list look complete with entries missing.
- Windows: a file that an antivirus or another reader held open for an instant made a `local` upload fail with "Access is denied". It is now retried for up to 300 ms.

## [0.2.0-beta.4] - 2026-12-22

Fixes two ways a push could empty the destination and still exit 0. Upgrade before the next push if `source` is, or may become, a symlink or junction, or if a build fills it.

### Added

- `push --allow-empty`: accepts a source with no files. Without it, a push that would delete files because the source has none is refused with exit 1, before anything is sent or deleted, and `plan` warns. This also applies to `--mirror` and to a target that only sends `files`.
- `push --force-delete`: deletes old files even when an upload fails (see below). Useful when the destination is full and only the deletion frees the space.

### Fixed

- A `source` that is a symlink or a junction was read as an empty folder, so the push deleted every file it had uploaded. The link is now followed, and a `source` that is not a folder is an error. Links **inside** the source are still skipped with a warning.
- A `local` target whose `path` is a link was listed as empty: every push sent everything again and removed files stayed on the destination. Since links are now followed, a `path` and a `source` that overlap once links are resolved are refused, and a state folder reached through a link is still protected from `--mirror`.
- Old files were deleted even when sending the new ones failed, which could leave a page pointing at a file that no longer existed. Deletions now wait for a push without upload failures and a warning says how many were postponed. A file replaced by a folder with the same name (or the opposite) still goes at once, because it blocks the upload.

### Security

- Windows: a config that nobody trusted could open a connection to another machine through `source` (`plan`, `push`, `validate`, `explain`) or `key` (`plan`, `push`) with a network path such as `//host/share`, with `${VAR}` already expanded in the host name. Nothing on another machine is touched before trust now, and a `key` on a network path makes the config sensitive, so it asks for trust once.
- Windows: a `source` that goes through a junction to a folder outside the project now asks for trust, as a symlink already did.
- A secret that is part of another secret (user `app`, password `app_x`) left the rest of the longer one visible in the output.
- `validate` and `explain` escape control characters in names that come from the config.
- Release binaries are built with Go 1.27.5, which fixes four standard library vulnerabilities reachable from `deployer` (GO-2026-7038, GO-2026-7049, GO-2026-7051, GO-2026-7052).

## [0.2.0-beta.3] - 2026-12-18

### Fixed

- `hooks.remote.before` failed on every first deploy: the command runs as `cd <path> || exit 1; ...` and `path` did not exist yet. `push` now creates `path` before the first remote hook (`plan` and `--dry-run` still create nothing).

## [0.2.0-beta.2] - 2026-12-18

### Added

- `port` accepts a text with `${VAR}` (for example `"port": "${DEPLOY_SSH_PORT}"`); the expanded value must be a whole number from 1 to 65535, otherwise using the target is a configuration error that names the field. A number still works as before; a plain text such as `"22"` is refused. A `${VAR}` in `port` makes the config sensitive, like any other target field.

## [0.2.0-beta.1] - 2026-12-18

Pre-release: see [Beta versions](docs/install.md#beta-versions).

### Added

- `hooks` on a target: `local.before`, `local.after`, `remote.before` and `remote.after` command lists (`remote` on SFTP only). `plan` lists them and runs none; `push` shows them in the confirmation question. `push --no-hooks` skips them. An empty plan with remote hooks or `local.after` still runs them (unless `--no-hooks`).
- `files` on a target: send a local file outside `source` (for example the production `.env`) to a path on the destination, with mode `600`, never deleted (not even with `--mirror`) and never shown in the output.
- `${VAR}` expansion of environment variables in the text fields of `deployer.json`; an undefined variable is a configuration error. `validate --target <name>` also requires that target's variables.
- `--json`: `plan.files`, `plan.hooks` and `result.hooks` (always a list). Output of hook commands keeps the last 64 KiB, with expanded `${VAR}` values replaced by `***`.
- `deploys.log` lines carry `hooks` and `hooks_ok`; `ok` also requires `hooks_ok`.
- Example config `docs/examples/node-hooks.json`, and a rule in the agent guide: read `plan.hooks` before `push`, never add hooks or `files` unasked.
- `deployer trust [-c file] [--json]`: records trust in the current `deployer.json`. `plan` and `push` ask `Confiar neste deployer.json? [s/N]` first when the config is sensitive (hooks, `files`, `${VAR}` in `source` or target fields, `password_env`, `source` outside the config folder, or any `local` target); without a terminal or with `--json` they fail with exit 2. Trust is stored per path with the sha256 of the file in `trust.json` in the state folder. Every `local` target asks for trust once. See `docs/design/trust.md`.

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

[0.3.0-beta.3]: https://github.com/BrendownFerreira/deployer/releases/tag/v0.3.0-beta.3
[0.3.0-beta.2]: https://github.com/BrendownFerreira/deployer/releases/tag/v0.3.0-beta.2
[0.3.0-beta.1]: https://github.com/BrendownFerreira/deployer/releases/tag/v0.3.0-beta.1
[0.2.0]: https://github.com/BrendownFerreira/deployer/releases/tag/v0.2.0
[0.2.0-beta.5]: https://github.com/BrendownFerreira/deployer/releases/tag/v0.2.0-beta.5
[0.2.0-beta.4]: https://github.com/BrendownFerreira/deployer/releases/tag/v0.2.0-beta.4
[0.2.0-beta.3]: https://github.com/BrendownFerreira/deployer/releases/tag/v0.2.0-beta.3
[0.2.0-beta.2]: https://github.com/BrendownFerreira/deployer/releases/tag/v0.2.0-beta.2
[0.2.0-beta.1]: https://github.com/BrendownFerreira/deployer/releases/tag/v0.2.0-beta.1
[0.1.0]: https://github.com/BrendownFerreira/deployer/releases/tag/v0.1.0
