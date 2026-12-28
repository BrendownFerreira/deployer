# `--json` output and exit codes

With `--json`, a command writes **one JSON object** to stdout instead of the human-readable text. The object always has `"format": 1`. If the shape changes incompatibly, `format` is bumped, so a consumer should check it.

Everything else stays where it was: errors still go to stderr as `erro: <message>`, and the exit code is the same with or without `--json`. Warnings are not printed in `--json` mode; they are in `warnings`.

## Which commands write the object, and when

Every command except `skill` and `help` accepts `--json`, but not all of them write the object every time:

| Command | Writes the object |
|---|---|
| `plan <target>` | Always: on success and on failure |
| `push <target>` | Always: on success and on failure |
| `pull <target>` (or `pull <project>`) | Always: on success and on failure |
| `validate` | Always: on success and on failure. The object has no `plan` and no `result` (both `null`) |
| `init` | Only when it fails (for example the file already exists). On success it prints `deployer.json criado` as text |
| `explain <path>` | Only when it fails. On success it prints text |
| `trust` | With `--json`, always: on success `{format, command, config, sha256, sensitive}` (no `plan`, `result` or `warnings`; `config` is the absolute path of the file; `sha256` also covers the content of the `env_file`, if there is one), on failure the usual object with `error` |
| `version --check` | Always; carries `update` and `version`. A failed check is a warning, not an error |
| `version` (without `--check`) | Never: prints the version as text |
| `skill install`, `skill update`, `skill show` | Never on success: `--json` is not an option of `skill`. Passing it is a usage error, which writes an object (see below) |

A usage error (unknown command, unknown flag, wrong number of arguments) with `--json` also writes an object, with `error` set and exit code 2. This includes `skill install --json`, `skill update --json` and `skill show --json`, whose `command` is `skill install` / `skill update` / `skill show`, and an unknown `skill` subcommand, whose `command` is `skill`.

## Shape

```json
{
  "format": 1,
  "command": "push",
  "target": "prod",
  "plan": { "...": "see below" },
  "result": { "...": "see below" },
  "warnings": [],
  "update": null,
  "error": "only present on failure"
}
```

| Field | Type | Meaning |
|---|---|---|
| `format` | integer | Always `1` |
| `command` | string | `plan`, `push`, `pull`, `validate`, `init`, `explain`, `trust`, `version`, `skill`, `skill install`, `skill update`, `skill show`. A `push --dry-run` reports `plan`; a `pull --dry-run` stays `pull`. For a usage error with an unknown command it is the word that was typed; `""` when an option came before the command |
| `target` | string | The target name; `""` for commands that take none and in some usage errors |
| `project` | string, optional | Only for `pull` of a config with `projects`: the project that was asked for. If the config cannot be read as JSON, `deployer` cannot tell that it has `projects`: `project` is absent and `target` holds the first argument |
| `plan` | object or `null` | The computed plan; its shape depends on `command` (below for `plan` and `push`, [`pull`](#pull) has its own). `null` when the command failed before a plan existed (bad config, connection error) and for `validate`, `init`, `explain`, `version` |
| `projects` | array, optional | Only for `plan` and `push` of a config with `projects`. `target` is then `""`, and `plan` and `result` are `null`. See [`projects`](#projects) |
| `result` | object or `null` | What `push` or `pull` did; its shape depends on `command`. See [When `result` is set](#when-result-is-set) and [`pull`](#pull) |
| `warnings` | array of strings | Always an array, possibly empty. Same texts as the `aviso:` lines in text mode, without duplicates and without secrets. Only `--json` has one more: `plan` and `validate` recommend the [guide for agents](coding-agents.md) when it is not installed (not in CI) |
| `update` | object or `null` | A newer release, `{ "current": "1.2.0", "latest": "1.4.0", "url": "https://github.com/BrendownFerreira/deployer/releases/tag/v1.4.0" }`, or `null`. Set by `plan`, `push` and `pull` when the command succeeded, by `plan`, `push`, `pull` and `validate` when the config has a key this version does not know, and by `version --check`. See [Update notice](install.md#updating) |
| `error` | string, optional | Present (and non-empty) only when the command failed with a message. Absent on success, and absent when a `push` or `pull` finished with failed items. A `pull` also exits 1 without it when an `after` did not run (only `warnings` says so, and `result.failed` may be empty) and, with `--dry-run`, when a source is in `error` (see `plan.sources[].error`). See [Exit codes](#exit-codes). It may have several lines (one per problem in the config). Secrets are replaced by `***` |
| `version` | string, optional | Only for `version --check`: the running version |

Treat unknown fields as additions; do not fail on them.

File and folder names are written as they are, control and bidirectional characters included (JSON escapes only part of them): filter them before showing them on a terminal.

### `plan`

Paths are relative to `source`, use `/` on every platform, and are listed in a stable order.

| Field | Type | Meaning |
|---|---|---|
| `first_deploy` | boolean | No earlier manifest exists for this target (or the newest one cannot be read, which is also a warning): everything in the source is uploaded and nothing is deleted unless `--mirror` |
| `mkdir` | string[] | Folders to create, shallowest first |
| `upload` | string[] | Files to upload. A file with an [owner](permissions.md#owner-and-group) rule that asks for setuid or setgid is sent again when its owner or mode is wrong, so it is here and not in `chmod` |
| `chmod` | object[] | `{ "path": "storage/app", "mode": "0775" }`: entries whose mode must change without being re-uploaded. `mode` is four octal digits |
| `delete` | string[] | Files (and symlinks) to delete. With `--mirror` this also holds the foreign files |
| `remove_dir` | string[] | Folders to remove once empty, deepest first |
| `drift` | string[] | Entries `deployer` uploaded earlier that changed on the destination since: files changed or vanished (also in `upload`, even when your copy changed too), modes changed by hand (set back by a `chmod`), and folders replaced by a link. A file in `delete` is not checked. A replaced folder is in both `drift` and `foreign` (only in `drift` when `state_dir` is below the link): the link is not overwritten, nothing below it is sent, and `warnings` names each one. The text plan leaves them out of **Divergências** |
| `foreign` | string[] | On the destination, not excluded, unknown to the last manifest. They are not touched. With `--mirror` they move to `delete` and this list is empty, except for what came from `files`, `send_as` or `folders` and was later dropped from the config, which is never deleted, and a folder replaced by a link, which is in `foreign`, `drift` and `delete` (only in `drift`, and kept, when `state_dir` is below the link) |
| `untracked_overwritten` | string[] | Files already on the destination that `deployer` never uploaded, and that an upload will overwrite |
| `files` | object[] | `{ "path": ".env", "action": "upload" }` for each `files` entry of the target, or `send_as` entry of the project; `action` is `upload` or `same`. Only the destination path, never the local origin or the content |
| `folders` | object[] | Only with `projects`. `{ "path": "storage/app", "mode": "2775", "action": "create" }` for each `folders` entry; `action` is `create`, `chmod` or `same`. What changes is also in `mkdir` and `chmod` |
| `owner` | object[] | Only with `projects`. `{ "path": "uploads", "owner": ":www-data" }` for each item whose [owner](permissions.md#owner-and-group) will be changed: what will be sent or created, and what exists with another owner. `owner` is `user`, `user:group` or `:group`, as the config asks. A different owner is not `drift` |
| `symlinks` | object[] | Only with `projects`. `{ "path": "public_html", "to": "public", "action": "create" }` for each link. `action` is `create`, `update` (it points somewhere else), `same`, `keep` (something else is there and stays), `backup` (what is there is renamed to the name in `backup`) or `replace` (what is there is **deleted**; for a folder, `items` is how many entries are inside) |
| `hooks` | object | The target's commands as written (`${VAR}` unexpanded): `{ "local": { "before": [], "after": [] }, "remote": { "before": [], "after": [] } }`. `plan` and `push --dry-run` list them without running anything. With `push --no-hooks` all four lists are empty |

All lists are always present (`[]` when empty, never `null`). A plan with no `mkdir`, `upload`, `chmod`, `owner`, `delete` or `remove_dir`, and with every link in `same` or `keep`, has nothing to apply, unless the target has remote hooks or `hooks.local.after` and `--no-hooks` is not given: then `push` still asks and runs them. Otherwise it ends right there with exit 0. `foreign` and `first_deploy` are informational.

Show the user `delete`, `remove_dir`, `drift`, `untracked_overwritten` and the `symlinks` in `update`, `backup` or `replace` before a push: those change or remove something that already exists. Also show every command in `hooks` and the `files` entries whose action is `upload`.

### `result`

| Field | Type | Meaning |
|---|---|---|
| `uploaded` | string[] | Files uploaded |
| `deleted` | string[] | Files deleted, and folders removed. When an upload fails, items of `plan.delete` and `plan.remove_dir` can be postponed: they are neither here nor in `failed`, and `warnings` says how many |
| `chmodded` | string[] | Entries whose mode was changed by a `chmod` action |
| `failed` | object[] | `{ "path": "...", "op": "upload", "error": "..." }`. `op` is one of `mkdir`, `upload`, `chown`, `chmod`, `delete`, `rmdir`, `symlink`, `skip` (`skip`: not tried, because its folder could not be created or, for a link, because an upload failed) |
| `hooks` | object[] | The hook commands that ran, in order: `{ "where": "remote", "phase": "after", "command": "sudo -n systemctl restart app", "exit_code": 0, "output": "..." }`. `where` is `local` or `remote`; `phase` is `before` or `after`. `exit_code` is `null` for a command interrupted by Ctrl-C or that could not be started. `output` holds the last 64 KiB, without color codes and with secrets replaced by `***` |

All lists are always present (`hooks` is `[]` when no hook ran, for example with `--no-hooks`). `failed` empty means every planned operation worked. A hook that exits non-zero makes the push exit 1 with `error` set (it names the phase, the command and the exit code); the failing command is the last item of `hooks`.

#### When `result` is set

| Situation | `result` |
|---|---|
| `push` ran and applied the plan (with or without failures) | the lists above |
| `push` with a plan that has nothing to apply | all lists empty (`hooks` holds whatever ran) |
| `push --dry-run` | `null` (the command is reported as `plan`) |
| `push` failed before applying: bad config, connection error, lock held, `--json` without `--yes`, cancelled | `null`, unless a `local.before` or `remote.before` hook already ran: then the lists are empty and `hooks` holds what ran (the `plan` may still be present) |

### `projects`

For a config with [several projects](projects.md), one item for each project and target in the command, in the order they are sent:

```json
{
  "format": 1,
  "command": "push",
  "target": "",
  "plan": null,
  "result": null,
  "warnings": [],
  "update": null,
  "projects": [
    { "project": "api", "target": "vps", "status": "done", "plan": { "...": "as above" }, "result": { "...": "as above" }, "warnings": [] },
    { "project": "site", "target": "vps", "status": "failed", "plan": { "...": "as above" }, "result": { "...": "as above" }, "warnings": [], "error": "..." }
  ],
  "error": "site → vps: ..."
}
```

| Field | Type | Meaning |
|---|---|---|
| `project`, `target` | string | The names in the config |
| `status` | string | `planned` (only in `plan` and `push --dry-run`), `done`, `failed` or `not_started` |
| `plan`, `result` | object or `null` | As in [`plan`](#plan) and [`result`](#result). A plan can be there with `not_started`: it was ready when the push stopped |
| `warnings` | string[] | The warnings of this item. The ones that belong to no project are in the `warnings` at the top |
| `error` | string, optional | Why this item failed |

`projects` is absent when the command failed before choosing what to send, for example with a bad config or one that is not trusted. When there is something to apply and `--yes` is missing, every item is `not_started`. An item in `done` is online even when a later one is `failed`.

## `pull`

`pull <target>` writes the same envelope, with `"command": "pull"` (also with `--dry-run`, where `result` is `null`). `plan` and `result` have their own shape:

```json
{
  "plan": {
    "sources": [{ "name": "logs", "state": "ok", "path": "storage/logs", "to": "storage/logs/prod", "available_files": 2, "available_bytes": 4513561, "same": 1, "hooks": { "local": { "before": [], "after": [] }, "remote": { "before": [], "after": [] } } }],
    "files": [{ "source": "logs", "path": "laravel.log", "size": 4508876, "mtime": "2026-12-22T16:58:00Z", "action": "download" }],
    "download_files": 1, "download_bytes": 4508876
  },
  "result": {
    "downloaded": [{ "source": "logs", "path": "laravel.log", "local": "storage/logs/prod/laravel.log", "bytes": 4508876 }],
    "verified": [], "failed": [], "hooks": []
  }
}
```

`plan.download_files` and `plan.download_bytes` count the `download` and `verify` items (a `verify` transfers the whole file). The plan is the one made before any hook ran; `result` also reflects the listing made after a `before` hook. With `--json` the plan is not shown to a person, so `pull` needs `--yes` when there is something to download or a command to run.

### `plan.sources`

| Field | Type | Meaning |
|---|---|---|
| `name` | string | Source name |
| `state` | string | `ok`; `created_by_hook` (not there yet, its `before` creates it); or `error` |
| `error` | string, optional | Only with `state: "error"`. Its numbers are then all zero |
| `path` | string | Path on the server, relative to the target's `path` |
| `to` | string | Destination, relative to the folder of `deployer.json` (with `projects`, to the `path` of the project) |
| `available_files`, `available_bytes` | integer | Everything in the source after `exclude`. An empty source is `ok` with 0 (and a warning) |
| `same` | integer | Asked files already up to date |
| `hooks` | object | The source's commands as written, same shape as `plan.hooks` above |

With `--dry-run`, a source in `error` makes the exit code 1; the others are still listed, and `falha (source) <name>: ...` goes to stderr, also with `--json`. Without `--dry-run`, it is also in `result.failed` with `op: "source"`.

### `plan.files`

| Field | Type | Meaning |
|---|---|---|
| `source` | string | Source name |
| `path` | string | Relative to the source; for a source that is a file, its name |
| `size` | integer | Size on the server |
| `mtime` | string or `null` | `null` when the target gives no date, and for a refused folder, which comes with `size` 0 and counts once |
| `action` | string | `download`, `verify` (same size as the file here, which has no matching record: it will be compared and, if different, it is a conflict, or overwritten with `--force`), `conflict`, `refused` or `same` |
| `reason` | string, optional | Only in `refused` and `conflict` |
| `overwrites` | boolean, optional | `true` when `--force` covers the file here: a conflict, which then shows as `download`, or a `verify`, overwritten only if different. Also with `--dry-run --force` |
| `replaces_bytes` | integer, optional | Only in a `download` that replaces a file here: the size of that file, 0 included. Absent when there is nothing to replace |

`same` items are listed only when the source has `latest` or was asked for by path (so you can tell which backup is current); otherwise they are only counted in `sources[].same`. To ask for one item, pass `source/path`; for a source that is a file, or that has `hooks`, just `source`.

### `result`

| Field | Type | Meaning |
|---|---|---|
| `downloaded` | object[] | `{ "source", "path", "local", "bytes" }`, `local` relative to the folder of `deployer.json` (with `projects`, to the folder of the project). `"grew": true` when the file grew during the copy: it holds the listed size, and the next `pull` fetches it again |
| `verified` | object[] | Same shape: files that were already identical here and were only recorded |
| `failed` | object[] | `{ "path", "op", "error" }`, as in `push`; `path` starts with the source name (a `source` failure is just the name). `op` is `conflict` (changed on this machine), `refused` (name that cannot be written here), `download` (the file did not come, or grew in a source with `after`) or `source` (the whole source: missing or unreadable, a failed hook, a destination that cannot be used or that `push` would send back, something found after `before`, or a source that changed on the server during the copy, which keeps its `after` hooks from running) |
| `hooks` | object[] | Like `result.hooks` of `push`, plus `source`. Unlike `push`, a hook that fails does not set `error`: it is a `source` item in `failed` |

All lists are always present.

- A source with `after` hooks in which a file grew lists that file twice, in `downloaded` (with `grew`) and in `failed` (`download`): adding both counts it twice.
- A source in `error` or skipped because of a conflict or refused file runs no command at all. An `after` hook of the plan that is not in `result.hooks` did not run, and a warning names it (`não rodou [...] depois: ...`), except for a skipped source, whose warning is `origem <name> pulada: resolva os conflitos antes; nenhum comando rodou`, and for a source the command never reached because it stopped midway. One interrupted midway is in `result.hooks` with `exit_code: null` and is also in that warning.
- When the command stops midway (network, local disk or Ctrl-C), `result` holds what was done, what never started is **not** in `result.failed`, and `error` is set. Check `error` too.

### When a destination would be pushed back

The command exits 2 with `plan` filled, `result` `null` and an `error` of several lines; each `exclude` line in it is already a JSON string, ready to paste into `deployer.json`. If it shows up only after a `before` hook, that source fails instead (exit 1).

### Warnings

Besides the ones shared with `push`, `warnings` may hold: an empty source (`vazia`, or `vazia ou sem permissão` on FTP); links and special files skipped (up to 20 per source, then one line `links ou arquivos especiais pulados em <source>: mais N (use -v para listar tudo)`; all of them with `-v`); files left out by `latest` while there is a `hooks.remote.after`; a `.gitignore` line for what git does not ignore (for a source that a `before` creates, only after that hook ran, never in `--dry-run`), or `não deu para conferir o .gitignore` when git does not answer (for example, it refuses the repository); a skipped source; an `after` that did not run; a file that grew during the copy.

`result` is `null` with `--dry-run` and when the command stops before downloading (bad config, connection error, lock held, `--yes` missing, cancelled at the question, a destination `push` would send back). After that it is set, also when the command is interrupted.

### Exit codes of `pull`

| Code | When |
|---|---|
| 0 | Everything asked is here (a file that grew is here up to the listed size, unless the source has `after` hooks); an empty source, with a warning; a `--dry-run` that could list everything, conflicts included |
| 1 | Network, a missing path, a link or special file asked for by name, a conflict or refused name, a failed file or hook, an `after` that could not run, `--yes` missing, cancelled |
| 2 | Configuration or usage: unknown source, `/path` on a source with `hooks`, `--force` with no source written, untrusted config, a destination `push` would send back |
| 3 | A push is running and a requested source has remote hooks (not with `--dry-run`) |

## Exit codes

| Code | Meaning | `error` |
|---|---|---|
| 0 | Success | absent |
| 1 | Error: network or login failure, no `--yes` where one is needed, cancelled, state not saved, or a `push` or `pull` in which some items failed (see [`pull`](#pull)) | present, except when the only problem is failed items or, in `pull`, an `after` that did not run (see `warnings`) or, with `--dry-run`, a source in `error` (see `plan.sources[].error`) |
| 2 | Configuration or usage error: invalid `deployer.json`, unknown target or `pull` source, bad flag, untrusted config, `--mirror` refused because the state folder's position is unknown or because [another project may be on the same destination](projects.md#two-projects-on-the-same-server), or a `pull` destination that `push` would send back | present |
| 3 | The target is in use: another push holds its lock. The message says who and since when. In `pull`, only when a requested source has remote hooks, and never with `--dry-run` | present |

A `plan`, `push` or `pull` on a sensitive config nobody trusted yet cannot ask with `--json`: it exits 2 with `error` containing `deployer.json não confiável: revise-o e rode deployer trust -c "<path>"` (the full message starts with `config: `). Run `deployer trust` (see [Trust](trust.md)) first. `--yes` does not count.

When a push finishes with failed items, the exit code is 1, `error` is absent, and `result.failed` lists each failure; each failure is also printed to stderr as `falha (<op>) <path>: <message>`. The saved state reflects only what succeeded, so running `push` again continues from there.

## Examples

These use the simple format, without `projects`: the argument is a target. A plan with one new file and one drifted file:

```console
$ deployer plan prod --json
{
  "format": 1,
  "command": "plan",
  "target": "prod",
  "plan": {
    "first_deploy": false,
    "mkdir": [],
    "upload": ["index.html", "new.txt"],
    "chmod": [],
    "delete": [],
    "remove_dir": [],
    "drift": ["index.html"],
    "foreign": [],
    "untracked_overwritten": [],
    "files": [],
    "hooks": { "local": { "before": [], "after": [] }, "remote": { "before": [], "after": [] } }
  },
  "result": null,
  "warnings": [],
  "update": null
}
```

(The real output is indented one item per line; it is condensed here.)

A push with no terminal needs `--yes`:

```console
$ deployer push prod --json
erro: push --json precisa de --yes          <- stderr
{ "format": 1, "command": "push", "target": "prod", "plan": { ... }, "result": null,
  "warnings": [], "update": null, "error": "push --json precisa de --yes" }
$ echo $?
1
```

("`push --json` needs `--yes`".) Reading it from a script:

```sh
deployer plan prod --json > plan.json
# inspect plan.json, then:
deployer push prod --yes --json > push.json
case $? in
  0) ;;                                  # ok
  3) echo "target is busy" ;;
  *) jq -r '.error // empty, (.result.failed[]? | "\(.op) \(.path): \(.error)")' push.json ;;
esac
```
