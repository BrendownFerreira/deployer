# `--json` output and exit codes

With `--json`, a command writes **one JSON object** to stdout instead of the human-readable text. The object always has `"format": 1`. If the shape changes incompatibly, `format` is bumped, so a consumer should check it.

Everything else stays where it was: errors still go to stderr as `erro: <message>`, and the exit code is the same with or without `--json`. Warnings are not printed in `--json` mode; they are in `warnings`.

## Which commands write the object, and when

Every command except `skill` accepts `--json`, but not all of them write the object every time:

| Command | Writes the object |
|---|---|
| `plan <target>` | Always: on success and on failure |
| `push <target>` | Always: on success and on failure |
| `validate` | Always: on success and on failure. The object has no `plan` and no `result` (both `null`) |
| `init` | Only when it fails (for example the file already exists). On success it prints `deployer.json criado` as text |
| `explain <path>` | Only when it fails. On success it prints text |
| `trust` | With `--json`, always: on success `{format, command, config, sha256, sensitive}` (no `plan`, `result` or `warnings`; `config` is the `-c` value as given), on failure the usual object with `error` |
| `version --check` | Always; carries `update` and `version`. A failed check is a warning, not an error |
| `version` (without `--check`) | Never: prints the version as text |
| `skill install`, `skill show` | Never on success: `--json` is not an option of `skill`. Passing it is a usage error, which writes an object (see below) |

A usage error (unknown command, unknown flag, wrong number of arguments) with `--json` also writes an object, with `error` set and exit code 2. This includes `skill install --json` and `skill show --json`, whose `command` is `skill install` / `skill show`.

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
| `command` | string | `plan`, `push`, `validate`, `init`, `explain`, `version`. A `push --dry-run` reports `plan`. For a usage error with an unknown command it is the word that was typed |
| `target` | string | The target name; `""` for commands that take none |
| `plan` | object or `null` | The computed plan. `null` when the command failed before a plan existed (bad config, connection error) and for `validate`, `init`, `explain`, `version` |
| `result` | object or `null` | What `push` did. Only `push` sets it. See [When `result` is set](#when-result-is-set) |
| `warnings` | array of strings | Always an array, possibly empty. Same texts as the `aviso:` lines in text mode, without duplicates and without secrets |
| `update` | object or `null` | A newer release, `{ "current": "1.2.0", "latest": "1.4.0", "url": "https://github.com/BrendownFerreira/deployer/releases/tag/v1.4.0" }`, or `null`. Set by `plan` and `push` when the command succeeded, by `plan`, `push` and `validate` when the config has a key this version does not know, and by `version --check`. See [Update notice](../README.md#update-notice-and-privacy) |
| `error` | string, optional | Present (and non-empty) only when the command failed with a message. Absent on success, and absent when a push finished with failed items (see [Exit codes](#exit-codes)). Secrets are replaced by `***` |
| `version` | string, optional | Only for `version --check`: the running version |

Treat unknown fields as additions; do not fail on them.

### `plan`

Paths are relative to `source`, use `/` on every platform, and are listed in a stable order.

| Field | Type | Meaning |
|---|---|---|
| `first_deploy` | boolean | No earlier manifest exists for this target (or the newest one cannot be read, which is also a warning): everything in the source is uploaded and nothing is deleted unless `--mirror` |
| `mkdir` | string[] | Folders to create, shallowest first |
| `upload` | string[] | Files to upload |
| `chmod` | object[] | `{ "path": "storage/app", "mode": "0775" }`: entries whose mode must change without being re-uploaded. `mode` is four octal digits |
| `delete` | string[] | Files (and symlinks) to delete. With `--mirror` this also holds the foreign files |
| `remove_dir` | string[] | Folders to remove once empty, deepest first |
| `drift` | string[] | Entries `deployer` uploaded earlier that changed on the destination since: files changed or vanished (re-uploaded), modes changed by hand (set back by a `chmod`), and folders replaced by a symlink |
| `foreign` | string[] | On the destination, not excluded, unknown to the last manifest. They are not touched. With `--mirror` they move to `delete` and this list is empty |
| `untracked_overwritten` | string[] | Files already on the destination that `deployer` never uploaded, and that an upload will overwrite |
| `files` | object[] | `{ "path": ".env", "action": "upload" }` for each `files` entry of the target; `action` is `upload` or `same`. Only the destination path, never the local origin or the content |
| `hooks` | object | The target's commands as written (`${VAR}` unexpanded): `{ "local": { "before": [], "after": [] }, "remote": { "before": [], "after": [] } }`. `plan` and `push --dry-run` list them without running anything. With `push --no-hooks` all four lists are empty |

All lists are always present (`[]` when empty, never `null`). A plan with no `mkdir`, `upload`, `chmod`, `delete` or `remove_dir` has nothing to apply, unless the target has remote hooks or `hooks.local.after` and `--no-hooks` is not given: then `push` still asks and runs them. Otherwise it ends right there with exit 0. `foreign` and `first_deploy` are informational.

Show the user `delete`, `remove_dir`, `drift` and `untracked_overwritten` before a push: those change or remove something that already exists. Also show every command in `hooks` and the `files` entries whose action is `upload`.

### `result`

| Field | Type | Meaning |
|---|---|---|
| `uploaded` | string[] | Files uploaded |
| `deleted` | string[] | Files deleted, and folders removed. When an upload fails, items of `plan.delete` and `plan.remove_dir` can be postponed: they are neither here nor in `failed`, and `warnings` says how many |
| `chmodded` | string[] | Entries whose mode was changed by a `chmod` action |
| `failed` | object[] | `{ "path": "...", "op": "upload", "error": "..." }`. `op` is one of `mkdir`, `upload`, `chmod`, `delete`, `rmdir`, `skip` (`skip`: not tried, because its folder could not be created) |
| `hooks` | object[] | The hook commands that ran, in order: `{ "where": "remote", "phase": "after", "command": "rc-service app restart", "exit_code": 0, "output": "..." }`. `where` is `local` or `remote`; `phase` is `before` or `after`. `exit_code` is `null` for a command interrupted by Ctrl-C or that could not be started. `output` holds the last 64 KiB, with secrets replaced by `***` |

All lists are always present (`hooks` is `[]` when no hook ran, for example with `--no-hooks`). `failed` empty means every planned operation worked. A hook that exits non-zero makes the push exit 1 with `error` set (it names the phase, the command and the exit code); the failing command is the last item of `hooks`.

#### When `result` is set

| Situation | `result` |
|---|---|
| `push` ran and applied the plan (with or without failures) | the lists above |
| `push` with a plan that has nothing to apply | all lists empty (`hooks` holds whatever ran) |
| `push --dry-run` | `null` (the command is reported as `plan`) |
| `push` failed before applying: bad config, connection error, lock held, `--json` without `--yes`, cancelled | `null` (the `plan` may still be present) |

## Exit codes

| Code | Meaning | `error` |
|---|---|---|
| 0 | Success | absent |
| 1 | Error: network or login failure, no `--yes` where one is needed, cancelled, state not saved, or a push in which some items failed | present, except when the only problem is failed items |
| 2 | Configuration or usage error: invalid `deployer.json`, unknown target, bad flag, `--mirror` refused because the state folder's position is unknown | present |
| 3 | The target is in use: another push holds its lock. The message says who and since when | present |

A `plan` or `push` on a sensitive config nobody trusted yet cannot ask with `--json`: it exits 2 with `error` containing `deployer.json não confiável: revise-o e rode deployer trust -c "<path>"` (the full message starts with `config: `). Run `deployer trust` (see the README) first. `--yes` does not count.

When a push finishes with failed items, the exit code is 1, `error` is absent, and `result.failed` lists each failure; each failure is also printed to stderr as `falha (<op>) <path>: <message>`. The saved state reflects only what succeeded, so running `push` again continues from there.

## Examples

A plan, with one file to upload and one drifted file:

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
