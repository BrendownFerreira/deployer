# Bringing files back

`deployer pull` copies files from the server to your computer: database backups, logs, user uploads. It brings only what is new, never deletes anything on your computer, and does not touch a file you edited.

`pull` needs v0.3.0 or newer, now [in beta](install.md#beta-versions).

- [Set it up](#set-it-up)
- [Reading the plan](#reading-the-plan)
- [Choosing what to bring](#choosing-what-to-bring)
- [When a file already exists here](#when-a-file-already-exists-here)
- [Backups outside the site folder](#backups-outside-the-site-folder)
- [Making a backup on demand](#making-a-backup-on-demand)
- [Safety](#safety)

## Set it up

Inside a [project](projects.md#bring-files-back-and-explain-a-path) (in the [simple format](schema.md#simple-format), a target), name each thing you want to bring. Each one is a *source*:

```json
"pull": {
  "database": { "path": "backups/database", "latest": 1 },
  "logs":     { "path": "storage/logs", "to": "server-logs" }
}
```

| Field | Meaning |
|---|---|
| `path` | The file or folder on the server, inside the target's `path` plus the project's `to` |
| `to` | Where to put it, starting from the project's `path`. If missing, the same as `path` |
| `latest` | How many files to bring, starting from the newest |
| `exclude` | Leave these out, with the same patterns as in a push |

Then add the destinations to `exclude`, at the root of the config, so that the next push does not send them back:

```json
"exclude": ["/backups/", "/server-logs/"]
```

If you forget, `pull` stops before downloading and shows the lines to add. Add them to `.gitignore` as well: backups do not belong in git, and `pull` warns when git would pick them up.

If you use `push --mirror`, also exclude the `path` of each source, even when it is not a folder of your project. Otherwise the mirror deletes the backups on the server.

Now run it. The first time, it asks for your [trust](trust.md):

```sh
deployer pull site
```

## Reading the plan

```
database: backups/database -> backups/database (1 de 2; --all mostra todos)
  + 2.sql  2 B  23/12/2026 09:30
logs: storage/logs -> server-logs (2 de 2)
  + laravel.log  3 B  23/12/2026 09:30
  ! queue.log  7 B  existe aqui, sem registro e com outro tamanho; --force sobrescreve
A baixar: 2 arquivos, 5 B. Conflitos: 1
Baixar? [s/N]
```

- `+` is a file to download. `1 de 2` means 1 of the 2 files there, because of `latest`.
- `!` is a conflict: a different `queue.log` already exists here, so it is left alone.
- `?` is a file that is already here with the same size. It is downloaded and compared.
- `=` is a file that is up to date, and `em dia` counts them.
- `substitui o daqui (27 B)` means that the file replaces yours, which has 27 bytes.
- `Recusados` are names that cannot be written on this computer.
- `Baixar?` means "Download?". Answer `y` to go on.

## Choosing what to bring

| Command | Brings |
|---|---|
| `deployer pull site` | Every source of the project `site` |
| `deployer pull site database logs` | The sources you name |
| `deployer pull site logs/laravel.log` | One file, or one folder, of a source |
| `deployer pull site database --all` | Every file, ignoring `latest` |

Add `--dry-run` to only see the plan, and `--yes` (or `-y`) to skip the question.

To get an older backup, list them with `deployer pull site database --all --dry-run`, then ask for the one you want: `deployer pull site database/<name>`.

## When a file already exists here

`deployer` remembers what it brought, so it can tell your edits from its own copies:

| The file here | What happens |
|---|---|
| Is the same as the server's | Nothing |
| Came from an earlier `pull`, and you did not change it | Replaced by the server's new version, **even if that one is smaller or empty** |
| Was changed by you, or came from somewhere else and is different | Conflict: it stays as it is |

To replace the files in conflict, name the source and add `--force`: `deployer pull site logs --force`. Until then `pull` exits with code 1, even if everything else arrived.

The record of what was brought is in the `pull` folder, inside the [state folder](deploying.md#where-the-history-is-kept) of your computer. Deleting it loses no file, but the next `pull` has only your copies to compare with: files that changed on the server since then become conflicts.

> **Give backups a name with the date.** If the server always writes `backup.sql`, each `pull` replaces the one you have.

`pull` never deletes anything here. To remove old backups from your computer, do it yourself or in a `local.after` [hook](hooks.md) of the source.

## Backups outside the site folder

A source is always inside the destination folder of its project. If your backups are somewhere else, create another project and target for them:

```json
{
  "exclude": [".env", ".env.*", "/backups/"],
  "projects": {
    "site": { "targets": ["prod"] },
    "backups": {
      "targets": ["backups"],
      "exclude": ["**"],
      "pull": { "database": { "path": "database", "to": "backups/database", "latest": 1 } }
    }
  },
  "targets": {
    "prod":    { "type": "sftp", "host": "example.com", "user": "deploy", "path": "/var/www/my-site" },
    "backups": { "type": "sftp", "host": "example.com", "user": "deploy", "path": "/var/backups/my-site" }
  }
}
```

`to` is where the files land in your project. The `"/backups/"` line keeps the next push from sending them back. Run `deployer pull backups`. The `"exclude": ["**"]` leaves out everything, so a `push` sends nothing to this target.

## Making a backup on demand

A source can have its own [hooks](hooks.md), on SFTP. This project makes a dump, brings it and deletes it from the server:

```json
"backups": {
  "targets": ["home"],
  "exclude": ["**"],
  "pull": {
    "dump": {
      "path": "dump",
      "hooks": {
        "remote": {
          "before": ["umask 077; mkdir -p dump && /var/www/my-site/dump.sh > dump/partial && mv dump/partial dump/db-$(date +%F-%H%M).sql"],
          "after":  ["rm -rf dump"]
        }
      }
    }
  }
}
```

`home` is a target like the ones above, with `"path": "/home/deploy"`. `dump.sh` stands for your own script, one that prints the dump. Add `"/dump/"` to the root `exclude`, then run `deployer pull backups`. The plan says `ainda não existe; o before a cria` and `0 arquivos`, because the dump does not exist yet. Answer `y`.

> **Keep dumps out of the web root.** If the web server publishes the folder, anyone can download your database. That is why this example is a project of its own, in the user's home. `umask 077` also keeps other users of the server from reading the file.

**The `after` commands run only when everything arrived.** After any failure, conflict, skipped link or change in the folder during the copy, they do not run: a warning names each command, and the exit code is 1. Your dump is still on the server.

If the source has a `before` and the plan already shows a conflict or a refused name, the whole source is skipped, and no command runs. `--force` accepts the conflicts of the plan, not one that appears after `before`.

Three tips:

- Write the dump under another name and rename it at the end, as above. `pull` cannot tell a file still being written from a finished one.
- Use a folder that only this dump uses. The `after` deletes all of it, and a file created there just before `after` runs would be deleted without having been copied.
- Add the destination to `.gitignore` before the first run. The files do not exist yet, so the plan cannot warn you.

If the folder never stops changing, `after` may never run. Let `before` move it aside, and point `path` at the new name.

A source with hooks is always brought whole: you cannot ask for one of its files. The hooks of the project itself do not run in a `pull`. While a push holds the target, a source with `remote` commands is refused, with exit code 3: wait, or name the other sources.

## Safety

`pull` treats the server as untrusted:

- Nothing is written outside the project folder, in `.git`, or over `deployer.json`.
- File names that could be dangerous (such as `.git` or `HEAD`), that your system cannot store, or that differ from another only in upper and lower case, are refused and listed.
- Links on the server are skipped, with a warning.
- Files are created so that only you can read them, on Linux.

More limits are in [Troubleshooting](troubleshooting.md#known-limits), and every field is in the [config reference](schema.md#pull).
