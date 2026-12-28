# `deployer.json` reference

Every field and rule. For a gentler start, see the [quick start](../README.md#quick-start) and the [guides](README.md).

On this page: [Top level](#top-level) · [Projects](#projects) · [Targets](#targets) · [Paths](#paths) · [Authentication](#authentication) · [State](#where-the-state-lives) · [Exclude](#exclude-semantics) · [Permissions](#permissions) · [Files](#files) · [Hooks](#hooks) · [Pull](#pull) · [Simple format](#simple-format) · [Variables](#variables) · [Complete example](#complete-example)

`deployer.json` lists *projects*, what to send, and *targets*, where to send it. It usually sits at the root of your project. `projects` needs v0.3.0; a file without it is the [simple format](#simple-format), which keeps working.

The machine-readable schema is [`schema/deployer.schema.json`](../schema/deployer.schema.json); put this line at the top of the file and most editors will validate and autocomplete it:

```json
"$schema": "https://raw.githubusercontent.com/BrendownFerreira/deployer/main/schema/deployer.schema.json"
```

The schema is strict: **an unknown field is an error**, which catches typos, and so is a repeated one. `deployer validate` checks the file against the schema and also compiles every `exclude` pattern and permission rule (an invalid glob, a relative value in `defaults`, a `!` rule), plus the [local target overlap](#paths) rule, and refuses a `pull` destination `to` that could never be written (reserved git names, names invalid on this system) or that is the config file itself (this check compares only the text of the path; `pull` also follows links); an invalid file exits with code 2.

Ready-made configs: [examples/laravel.json](examples/laravel.json), [examples/laravel-shared-hosting.json](examples/laravel-shared-hosting.json), [examples/node.json](examples/node.json), [examples/node-hooks.json](examples/node-hooks.json), [examples/static.json](examples/static.json), [examples/multi-project.json](examples/multi-project.json).

A password or passphrase can be text here, a file, or a variable: see [Passwords and passphrases](targets.md#passwords-and-passphrases).

## Top level

| Field | Required | Default | Meaning |
|---|---|---|---|
| `$schema` | no | | Schema URL, for editors. Ignored by `deployer` |
| `env_file` | no | none | File with `NAME=value` lines, relative to the folder of `deployer.json`. See [Variables](#variables) |
| `projects` | **yes**, except in the [simple format](#simple-format) | | Object of named projects; at least one. See [Projects](#projects) |
| `exclude` | no | `[]` | gitignore-style patterns for every project, before its own. See [Exclude semantics](#exclude-semantics) |
| `permissions` | no | none | File and folder modes for every project, before its own. See [Permissions](#permissions) |
| `targets` | **yes** | | Object of named targets; at least one |

`source` at the top is an error with `projects`: it goes inside each project.

## Projects

The guide is [Several projects in one config](projects.md); this section lists the fields. `projects.<name>` is an object:

| Field | Required | Default | Meaning |
|---|---|---|---|
| `targets` | **yes**, or inherited | | Names of the targets, in the order to send |
| `path` | no | `.` | Folder of the project, relative to the folder of `deployer.json`. No `${VAR}` |
| `source` | no | `.` | Folder to deploy, relative to `path` |
| `to` | no | none | Folder inside the `path` of the target. Relative, with `/`, without `..` |
| `extends` | no | none | Name of another project to start from. A field written here replaces the inherited one; only `exclude` is added |
| `env_file` | no | none | Variables of this project, relative to `path`. They win over the `env_file` at the top; the terminal wins over both |
| `exclude`, `permissions` | no | none | Added after the ones at the top. Patterns start from `source`. See [Exclude](#exclude-semantics) and [Permissions](#permissions) |
| `send_as` | no | none | `local file: destination`, or `{ "to": destination, "if_exists": "replace" or "keep" }`. `replace` is the default. See [Send a file with another name](projects.md#send-a-file-with-another-name) |
| `folders` | no | none | `destination folder: mode`, or `{ "mode": mode, "if_exists": "keep" }`. See [Create folders on the server](projects.md#create-folders-on-the-server) |
| `symlinks` | no | none | `link: where it points`, or `{ "to": where it points, "if_exists": "keep", "backup" or "replace" }`. Not on FTP. See [Create links on the server](projects.md#create-links-on-the-server) |
| `hooks` | no | none | See [Hooks](#hooks). Local commands run in `path` |
| `pull` | no | none | See [Pull](#pull); `to` starts from `path`. See [Bring files back](projects.md#bring-files-back-and-explain-a-path) |

Two projects cannot have [the same destination, or one inside the other](projects.md#two-projects-on-the-same-server).

## Targets

`targets.<name>` is an object with the connection only. `<name>` is any non-empty string. `exclude`, `permissions`, `files`, `hooks` and `pull` inside a target are an error with `projects`: they go inside the project.

| Field | Applies to | Required | Default | Meaning |
|---|---|---|---|---|
| `type` | all | **yes** | | `sftp`, `ftp` or `local` |
| `path` | all | **yes** | | Project folder on the destination (see [Paths](#paths)) |
| `host` | sftp, ftp | **yes** | | Server name or address |
| `user` | sftp, ftp | **yes** | | Login name |
| `port` | sftp, ftp | no | 22 (sftp); 21 (ftp); 990 (ftp with `tls: "implicit"`) | TCP port, 1 to 65535, or a string with `${VAR}` (such as `"${DEPLOY_SSH_PORT}"`) that expands to one. A value you set always wins |
| `key_file` | sftp | no | | Path of the private key. `~` is expanded, and a relative path starts from the folder of `deployer.json` |
| `key` | sftp | no | | Older name of `key_file`, which still works. The one difference: a relative path starts from the folder where you run the command. Not together with `key_file` |
| `passphrase` | sftp | no | | The key's passphrase, as text or `${VAR}` |
| `passphrase_file` | sftp | no | | File with the passphrase. Same rules as `password_file` |
| `passphrase_env` | sftp | no | | Name of the environment variable holding the key's passphrase |
| `password` | sftp, ftp | no | | The password, as text or `${VAR}` |
| `password_file` | sftp, ftp | no | | File with only the password: UTF-8, up to 64 KiB. `~` is expanded, and a relative path starts from the folder of `deployer.json`. One line break at the end is ignored. It is read when `deployer` connects, never by `validate` |
| `password_env` | sftp, ftp | no | | Name of the environment variable holding the password |
| `tls` | ftp | no | `explicit` | `explicit`, `implicit` or `none`. `none` is plain text and warns on every run |
| `state_dir` | all | no | see [State](#where-the-state-lives) | Folder for deploy state, on the destination |
| `keep` | all | no | 5 | How many manifests to keep (at least 1) |
| `concurrency` | all | no | 8 (sftp, local); 4 (ftp) | How many files to transfer at the same time (at least 1). On SFTP, also how many folders to read. See [Speed](deploying.md#speed) |

The schema checks field names, types and ranges. Fields that do not apply to a type (for example `tls` on an `sftp` target) are accepted by the schema and have no effect.

### Paths

| Target type | A relative `path` or `state_dir` is relative to |
|---|---|
| `local` | the folder that holds `deployer.json` (it is resolved to an absolute path when the file is loaded) |
| `sftp`, `ftp` | the login directory of the server |

The `path` of a `local` target (plus `to`) must not be the folder that is sent (`source`), be inside it, or contain it: a target inside the source would grow by one level on every push, and one that contains the source would be wiped by `--mirror`. Loading such a config is a configuration error (exit 2). The paths are compared after resolving them, ignoring letter case on Windows. Sibling folders with a common prefix (`app` and `app2`) are fine.

On Windows, a `local` target refuses to write, create or delete through a path with a segment ending in a dot or a space, including `path` and `state_dir`: a `push` with those fields written that way fails entirely.

`push --mirror` must be sure the state folder is not inside the target folder, otherwise it could delete its own manifests and lock. If one of `path` and `state_dir` is relative, the other is absolute and the server does not report a home folder, it cannot tell and refuses with a configuration error (exit 2). **Write absolute paths for `path` and `state_dir`** on `sftp` and `ftp` targets. Without `--mirror` the same situation is only a warning.

### Authentication

Which login SFTP tries first is in [Targets and login](targets.md#sftp). Only one of `password`, `password_file` and `password_env` may be set, and only one of `passphrase`, `passphrase_file` and `passphrase_env`; otherwise the config is refused (exit 2). The passphrase serves both `key_file` and the `DEPLOYER_SSH_KEY` key. The files named by `key_file`, `password_file` and `passphrase_file`, of any target, are never sent, not even with a `!` in `exclude`. The server's host key is checked against `~/.ssh/known_hosts`; use `push --target <name> --accept-new-host` once to trust a new host (with `--dry-run`, it trusts it without pushing; `plan` has no such flag). Without `--target`, it accepts the new key of every server of the push.

FTP logs in with `user` and the password. If `password_env` names a variable that is empty or unset, the connection fails with an error that names the variable.

### Where the state lives

First rule that applies:

1. `state_dir` of the target, when set.
2. `sftp`: on the server, in the login's home, `~/.local/state/deployer/`, when the server tells where it is.
3. Otherwise on the machine that runs `deployer`: Windows `%LOCALAPPDATA%\deployer\state\`, Linux `$XDG_STATE_HOME/deployer/` (default `~/.local/state/deployer/`). `plan` then warns that the state exists only on this machine.

FTP never stores state on the server by default, because the FTP root is often the public web folder. Setting `state_dir` is how you opt in; point it outside the public root.

Each target gets a subfolder named after a short hash of type, host, port, path and user, so several projects, and several accounts on the same host and folder, can share one server.

## Exclude semantics

Patterns follow gitignore, relative to the `source` of the project:

| Pattern | Matches |
|---|---|
| `dir/` | any folder named `dir`, at any depth (and so everything below it) |
| `.env`, `*.log` | a file or folder with that name, at any depth |
| `storage/logs/*` | a pattern containing `/` is anchored at `source`; this one matches the contents of `storage/logs`, not the folder itself |
| `**/cache/*` | `**` crosses folders |
| `/dist` | a leading `/` anchors the pattern at `source` |
| `!keep.txt` | re-includes what an earlier pattern excluded |
| `**` | alone, everything below `source` |
| `# note` | a pattern that starts with `#` is a comment and matches nothing |

The last matching pattern wins. As in gitignore, trailing spaces are dropped unless escaped with a backslash (`a\ `), and `\#` and `\!` match a name that starts with `#` or `!`. An empty or invalid pattern is a configuration error, reported by `validate` as well as `plan` and `push`.

What exclusion means here:

- **An excluded path is never uploaded, never deleted and never overwritten on the destination.** It is skipped on both sides, like rsync's `--exclude`. That is why `.env`, logs, caches and user uploads stay intact.
- Always excluded, even if they are not in the list: `.git/`, the `deployer.json` at the root of `source` (a `deployer.json` in a subfolder is a normal file), the config file given with `-c` when it lives inside `source`, and the temporary files of `deployer` (`<name>.<hex>.deployer-tmp`).
- As in gitignore, a file whose parent folder is excluded cannot be re-included with `!`. The listing of the destination does not descend into excluded folders either, which saves a long scan of huge upload trees over FTP.
- `folder/*` excludes the contents but **not the folder**, so the folder is created on the destination. This is how `storage/logs/` and `storage/framework/cache/` exist after the first Laravel deploy. Write `folder/` to exclude the folder itself.
- Folders are tracked like files. Empty source folders, and folders whose contents are all excluded, are created. They are deleted by the same rule as files (only ones `deployer` created, and only once empty), unless they match an `exclude` pattern.

`deployer explain <path>` shows whether a path is excluded and which pattern decided it. See [explain a path](projects.md#bring-files-back-and-explain-a-path) for `--project` and `--target`. In the [simple format](#simple-format), add `--target <name>` to include the rules of the target.

## Permissions

```json
"permissions": {
  "preset": "laravel",
  "defaults": { "file": "0644", "dir": "0755" },
  "rules": {
    "storage/**":         "g+w",
    "bootstrap/cache/**": "g+w",
    "artisan":            "+x",
    "public/uploads/":    { "dir": "2775", "file": "0664" }
  }
}
```

| Field | Meaning |
|---|---|
| `preset` | A named list of rules. The only preset is `laravel` |
| `defaults` | Starting mode for `file` and `dir`. Octal only. Built-in defaults: files `0644`, folders `0755` |
| `rules` | Object of `pattern: value`. The patterns use the same syntax as `exclude`, except that `!` negation is not allowed. Rules apply in the order written |
| `owner` | Object of `pattern: "user"`, `"user:group"` or `":group"`. Not in the simple format, not on FTP nor on a local folder on Windows. See [Owner and group](permissions.md#owner-and-group) |

A **value** is one of:

- relative, like `chmod`: `g+w`, `+x`, `o-r`, `u=rw,go=r`. It changes the current mode. The letters are `r`, `w`, `x`, `s` and `t`; `X` is not accepted;
- octal, 3 or 4 digits: `"0640"`, `"2775"`. It replaces the current mode;
- an object `{ "dir": <value>, "file": <value> }` with different values for folders and files. A plain string applies to both. With the default folder mode `0755`, relative `x` on a folder changes nothing visible, because it already has `x`; it does matter after an octal value without `x` (for example `"0644"` on a folder).

**Order of evaluation:** `defaults`, then the preset, then `rules` in the order written. The root `permissions` come before the project's. Relative values accumulate and octal values reset, so the result is predictable from reading the file. As in gitignore, `dir/**` matches the contents of `dir` but not `dir` itself.

The `laravel` preset is `g+w` on `storage/` and `bootstrap/cache/` and everything under them, and `+x` on `artisan`.

How modes are applied: SFTP always applies them. FTP applies them with `SITE CHMOD`; if the server refuses, `deployer` warns and carries on without them, and records them as not applied, so the next push tries again. On a `local` target they are applied where the operating system supports it, and not applied on Windows. The source file's own mode is never used.

The manifest records each entry's mode, so a changed rule appears in the plan as `chmod` even when no file changed, and a mode altered by hand on the server is reported as drift and fixed on the next push. FTP cannot read modes: there, a mode is applied again only when the rule changes. Excluded paths are never touched.

## Files

`send_as` in a project (`files` in the [simple format](#simple-format), with the two sides the other way round) sends a local file, typically the production `.env`, to a path on the destination.

```json
"send_as": { "${SECRETS_DIR}/my-app.prod.env": ".env" }
```

The rules below are the same for both.

- **Destination**: a path relative to the destination folder, with `/`. It cannot be absolute, contain `..` or end in `/`. It is always a file.
- **Origin**: a local file, relative to the project's `path` (in the simple format, to the folder that holds `deployer.json`). It may live outside `source` and outside the repository. It must exist and be a regular file at `plan` and `push`; otherwise it is a configuration error (exit 2).
- A destination that also exists in `source` and is not excluded is a configuration error (two origins for one file).
- With `send_as`, the file is sent even if it is in `exclude`, and not under its own name too.
- Entries go in the plan as ordinary uploads (`plan.files` in [`--json`](json-output.md)), compared by hash: they are sent only when they changed or the destination does not match the manifest.
- Each destination is **implicitly excluded**: `deployer` never deletes it, not with `--mirror` and not after you remove the entry. If the destination is inside an excluded folder, existing parent folders are left alone (no `mkdir`, no `chmod`); missing ones are created. A parent folder that is a link on the destination is refused (exit 1): the file would land outside the target's `path`. If `source` has that folder too, the usual rule applies: nothing is sent under it and a warning says so.
- Mode: `600` where the target supports chmod. `defaults` and `preset` do not apply to these destinations; only the `permissions.rules` that match them do, evaluated on top of `600`. If an FTP server refuses `SITE CHMOD`, the file is still sent and a warning names it.
- A destination that already exists and that `deployer` never uploaded is overwritten, with a warning in `plan` and in the `push` question.
- The content never appears in the output, in `--json`, in `deploys.log` or in an error message. The local path appears only in the [trust](trust.md) summary.

## Hooks

```json
"hooks": {
  "local":  { "before": ["npm run build"], "after": [] },
  "remote": { "before": ["[ ! -f scripts/backup.sh ] || sh scripts/backup.sh"], "after": ["npm ci --omit=dev", "sudo -n systemctl restart app"] }
}
```

`hooks` lives inside a [project](#projects) (in the simple format, inside a target), never at the root. The four lists (`local.before`, `local.after`, `remote.before`, `remote.after`) are optional; each item is a non-empty command string. `hooks.remote` on a target that is not `sftp` is a configuration error (exit 2).

| Phase | When |
|---|---|
| `local.before` | Before the source is scanned, so a build can produce what gets uploaded. It runs before the confirmation question |
| `remote.before` | After you confirm, before any upload; holds the lock |
| `remote.after` | After the upload, only if nothing failed; holds the lock |
| `local.after` | After `remote.after`, only if nothing failed |

- **Where they run.** Local: `sh -c` (Linux) or `cmd /S /C` (Windows), in the project's `path` (in the simple format, the folder of `deployer.json`), with the environment of the `deployer` process. Remote: one SSH session per command, over the transfer connection, as `cd <path> || exit 1; <command>` (the `exit` keeps a `;`, `||` or newline in the command from running in the user's home when `path` does not exist yet), in the user's login shell, without a pseudo-terminal. Before the first remote hook, `push` creates `path` if it does not exist yet (the upload would create it anyway), so `remote.before` also works on the first deploy; `plan` and `--dry-run` create nothing.
- **Order and failure.** One command at a time, in list order. A non-zero exit stops the rest of the phase and the phases after it (exit 1). A failure in `local.before` happens before anything connects; in `remote.before` nothing is uploaded and the lock is released; in `remote.after` the files are already uploaded and the manifest is saved.
- **Output.** In text mode, each command is announced as `> [remoto] <command>` / `> [local] <command>` and its output goes to stderr in real time. With `--json` the output is captured into `result.hooks`, keeping the last 64 KiB of each command.
- **Empty plan.** A push whose plan is empty but that has `remote` hooks or `local.after` still asks (or follows with `--yes`) and runs them: "only restart the service" is a push with no changes. It records no new manifest but writes the `deploys.log` line.
- **`--no-hooks`** on `push` skips every hook; `send_as` files are still sent. `plan` and `push --dry-run` never run a hook. When `local.before` exists, `plan` warns that the plan does not reflect the build.
- **Ctrl-C** stops before the next hook command (a running remote command is cut by closing its session, but the server may keep the process for a while), and `after` hooks never run after a cancel. A failure or Ctrl-C in `remote.before` still writes the `deploys.log` line, with `hooks_ok` and `ok` false.
- **Trust.** Hooks run arbitrary commands, often as `root`, from a file you can version. `plan` and the `push` question list every command before any remote execution. Do not add hooks to a config you do not trust.

## Pull

```json
"pull": {
  "database": { "path": "storage/app/private/backups/database", "latest": 1 },
  "logs":     { "path": "storage/logs", "to": "storage/logs/prod", "exclude": [".gitignore"] }
}
```

`pull` lives inside a [project](#projects) (in the simple format, inside a target); each key is a **source**. A source name is not empty, has no `/`, `\` or control character and does not start with `-`. At least one source when the key is present. See [Bringing files back](pull.md) for how the command behaves.

| Field | Required | Meaning |
|---|---|---|
| `path` | **yes** | File or folder on the server, relative to the target's `path` plus the project's `to`, with `/`, without `..`, no trailing `/` and no `.` segment |
| `to` | no | Destination, relative to the project's `path` (in the simple format, to the folder of `deployer.json`), same rules; default: equal to `path`. A file source becomes a file, a folder a folder. If `source` is not the root and the files should land in it, write it: `"to": "public/uploads"` |
| `latest` | no | Integer of at least 1: only the N files with the newest date (tie: the greatest name) |
| `exclude` | no | Same syntax as `exclude`, relative to the source, **without the fixed exclusions of `push`**: a `deployer.json` in the source is an ordinary file, and `.git` shows up as refused |
| `hooks` | no | Same shape as [`hooks`](#hooks); `remote` only on `sftp` |

- `${VAR}` works only in `hooks`; in `path`, `to` or `exclude` it is an error.
- `latest` and `exclude` have no effect when the source is a file.
- Two destinations of one `pull` cannot be equal or contain one another (exit 2, naming both).
- On Windows, a segment of `to` ending in a dot or a space is an error (exit 2) for every command, also when `to` comes from `path`: a source whose `path` ends like that needs a written `to`. Linux accepts it.
- **What comes back must not be pushed again.** Every file and folder `pull` would create inside `source` must be excluded from the push of **every** project (in the simple format, every target), by the `exclude` written in the config (root and project or target) or the fixed exclusions; the implicit exclusion of `send_as` and `files` does not count. Otherwise nothing is downloaded (exit 2) and the message gives the `exclude` lines. Only `exclude` is checked: a `send_as` or `files` entry, of any project or target, whose local file is inside the `to` of a source sends what came from the server on the next push.

## Simple format

A file without `projects` describes one project. It keeps working, with no plan to remove it, and it is the only format v0.2.0 reads.

```json
{
  "source": ".",
  "exclude": [".env", ".env.*", "node_modules/"],
  "targets": {
    "prod": {
      "type": "sftp",
      "host": "example.com",
      "user": "deploy",
      "path": "/var/www/my-site",
      "files": { ".env": "../secrets/my-site.env" }
    }
  }
}
```

It differs from the rest of this page in these points:

- `source`, `exclude` and `permissions` go at the top. `source` is the folder to deploy, relative to the folder that holds `deployer.json` (default `.`; an absolute path is used as is).
- What a project has goes inside each target:

| Field of a target | Meaning |
|---|---|
| `exclude` | Extra patterns, **added after** the root ones |
| `permissions` | Extra permission settings, applied **after** the root ones |
| `files` | `destination: local file`. See [Files](#files) |
| `hooks` | See [Hooks](#hooks). `hooks.remote` only on `sftp` |
| `pull` | See [Pull](#pull) |

- There is no `send_as`, `folders`, `symlinks` or `permissions.owner`.
- Commands take a target name: `deployer push prod`, `deployer pull prod`.
- Every local path starts from the folder of `deployer.json`.

To change to `projects`, see [Moving from the simple format](projects.md#moving-from-the-simple-format).

## Variables

Text fields can use `${NAME}` (`NAME` matching `[A-Za-z_][A-Za-z0-9_]*`), replaced by the environment variable. `$$` is a literal `$`. A bare `$NAME` is **not** expanded, so shell variables in hook commands (`echo $HOME`) reach the shell unchanged.

Where it works:

| Place | Fields |
|---|---|
| Root | `source` (simple format) |
| Target | `host`, `user`, `path`, `key_file`, `key`, `state_dir`, the `password` and `passphrase` fields, `port` |
| Project (in the simple format, a target) | `source`, `exclude`, the **left side** of `send_as` (the **values** of `files`), the commands of `hooks` |
| Source of `pull` | only the commands of its `hooks`; a variable used only there does not stop `plan` or `push` |
| Nowhere else | `keep`, `concurrency`, `tls`, the destination names of `send_as` and `files`, `path` and `to` of a project, `folders` and `symlinks` are literal, because the schema checks them before expansion |

- **`port`**: the expanded value must be a whole number from 1 to 65535, otherwise using the target is a configuration error that names the field, not the value. A quoted number such as `"22"` is refused: write it without quotes.
- **When**: after the schema check and before the other checks, which therefore see the expanded values.
- **Undefined is an error** (exit 2) that names the variable. Defined and empty is accepted, except in `host`, `user`, `path`, `key_file`, `key`, `state_dir`, the `password` and `passphrase` fields and the file names in `send_as` and `files`, which must not be empty: an empty result is a configuration error naming the field. A malformed expression is an error that names the field, for example `files[".env"]: ${...} inválido` (with `projects`, `send_as para ".env"`), never the value.
- `pull` needs the target's connection variables and those of the hooks of the requested sources. When something it brings would fall inside `source`, it also needs the variables used in the `exclude` of **every** project (in the simple format, every target); otherwise it exits 2, naming the target and the variable.
- `plan` and `push` expand only `source` and what they send: a variable used only by another target need not exist. The exception is the path of a secret file that may be inside what is sent: see [Targets and login](targets.md#passwords-and-passphrases). `source` is expanded when the file is loaded, so every command (`validate` included) requires the variables it uses. `validate` checks the syntax of every `${...}` in the targets but does not require their variables (it runs in CI, where they are usually missing); `validate --target <name>` expands that target and requires the variables `push` uses; a variable used only in the `hooks` of a `pull` source is required by `pull`, not by `validate`.
- **`env_file`** gives values to `${VAR}` and to the variables named by `password_env` and `passphrase_env`. The environment of the process wins over the file, and the file does not change the environment that hooks see. A file that does not exist is not an error; a missing variable still is. It must be a regular UTF-8 file of up to 1 MiB, not on another machine, and `env_file` itself does not accept `${VAR}`.
  - One `NAME=value` per line, with an optional `export ` before it. Lines that start with `#` are comments, and so is what follows ` #` in a value without quotes. Quotes, `"` or `'`, around the whole value are removed. The rest is taken as written: no escapes, and no `${VAR}` inside. When a name repeats, the last line wins.
  - It is never sent, whatever `exclude` says, and its content is part of the [trust](trust.md): a change asks again.
- **In hook commands**, `${VAR}` is replaced by the *local* value before the command goes to the server. To use a variable of the server, write `$NAME` or `$${NAME}`.
- **Commands are shown raw**: `plan`, the `push` question, `--json` and the `> [remoto] ...` lines show the command as written, with `${VAR}` unexpanded. The values expanded inside hooks are also scrubbed from command output and replaced by `***`; for a multi-line value, each line of 4 or more characters is masked as well. That hides them from the output only: see [why a password should not be there](hooks.md#variables).

Full example: [examples/node-hooks.json](examples/node-hooks.json).

## Complete example

A Laravel project. The web server must publish only its `public/` folder: on shared hosting, point the domain at `/my-app/public`, or [use a link](hooks.md#laravel-on-shared-hosting-with-ssh). Sending the whole project to `public_html` would let anyone download its files.

See [examples/laravel.json](examples/laravel.json).
