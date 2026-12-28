# How deploys work

- [Reading a plan](#reading-a-plan)
- [Choosing what is sent](#choosing-what-is-sent)
- [What gets deleted](#what-gets-deleted)
- [When a push fails](#when-a-push-fails)
- [Where the history is kept](#where-the-history-is-kept)
- [Two people pushing at once](#two-people-pushing-at-once)

## Reading a plan

A plan starts with one line of totals, followed by sections. Only the sections with something in them appear. Before you push, read the ones marked with ⚠ in this table: they change something that already exists on the server.

| Section | Meaning |
|---|---|
| `Divergências` ⚠ | Files changed or deleted on the server since the last push, by someone or by a push that was cut off. **The push replaces them with your version**, so save any fix made there first |
| `Pastas novas` | Folders to create |
| `Enviar` | Files to upload |
| `Permissões (chmod)` | Permissions to change |
| `Apagar` ⚠ | Files to delete, because you removed them from the project. The plan does not say if they were changed on the server |
| `Pastas a remover` ⚠ | Empty folders to delete |
| `Estrangeiros` | Files on the server that `deployer` did not send. They are left alone. The title mentions `--mirror`, which would **delete** them: ignore it unless you want that |
| `Não rastreados que serão sobrescritos` ⚠ | Files that were already on the server and that yours will replace. Common on the first deploy to a site that is already online |
| `Arquivos de files`, `Arquivos de send_as` | Your [extra files](hooks.md#extra-files-send-the-env): `+` will be sent, `=` did not change |
| `Comandos` | The [hooks](hooks.md) that the push will run |

`Nada a fazer.` means there is nothing to do, and `push` ends without asking.

To skip the question, use `deployer push -y` (or `--yes`). Think twice before you add `-y` to `--mirror`: together they delete what `deployer` did not send, without asking.

While it works, a line at the bottom of the terminal shows the progress of `plan` and `push`:

```
Lendo o destino... 8412 itens
Enviando 63% (1204 de 1911 arquivos, 41,2 MB de 65,0 MB) vendor/autoload.php
```

The first one counts what it finds on the server: the total is not known, so there is no percentage. The line disappears at the end. It is not shown with `--json`, nor when the output goes to a file or a script.

Long lists stop at 20 lines; add `-v` to see everything. Warnings start with `aviso:`.

How changes on the server are noticed: by size and date on SFTP and local folders. Some FTP servers do not give exact dates; there, only the size is compared, and a warning says so.

## Speed

On SFTP, `concurrency` sets how many files are sent, and how many folders of the server are read, at the same time. The default is 8. To change it, add this line to the target:

```json
"concurrency": 16
```

A higher number helps most when the server is far away or the project has many folders, such as `vendor`. If the server starts to refuse or drop connections, lower it. On FTP it applies only to the files: each one needs its own connection, and shared hosting limits those, so the default there is 4.

Folders in `exclude` are not read at all.

## Choosing what is sent

`exclude` lists what stays out, with the same patterns as `.gitignore`:

```json
"exclude": [".env", ".env.*", "node_modules/", "*.log", "storage/logs/*"]
```

**An excluded file is never uploaded, never replaced and never deleted on the server.** That is how the server's own `.env` and uploads survive every deploy. The only exception is a file you name in [`send_as`](hooks.md#extra-files-send-the-env): it is sent, and replaces the one there.

`.git/`, `deployer.json`, and the `env_file`, key and password files it names are always excluded. To send only a build folder, set `"source": "dist"` in the project.

To find out why a file is or is not sent:

```console
$ deployer explain storage/logs/app.log
storage/logs/app.log
  excluído por "storage/logs/*"
  ...
```

`excluído por` means "excluded by", and `incluído` means "included". When several patterns match, the last one decides. The pattern rules are in the [config reference](schema.md#exclude-semantics).

## What gets deleted

`deployer` remembers every file it uploads. It deletes a file only when it uploaded that file **and** you removed it from your project.

Three options change this. Look at the plan before using them:

| Option of `push` | Effect |
|---|---|
| `--mirror` | Also deletes the files `deployer` did not send, so the server matches your project. Excluded files still stay |
| `--allow-empty` | Accepts a project folder with no files, which deletes everything `deployer` sent. Without it the push is refused, in case your build failed |
| `--force-delete` | Deletes the old files even if some upload failed, for example on a full disk |

`plan` always shows a normal push. To see what `--mirror` would do, run `deployer push --mirror --dry-run`.

## When a push fails

Nothing is left half written. Each file is sent under a temporary name and then renamed, so visitors never get half a file. Some FTP servers cannot replace a file in one step; the file is then missing for an instant, and a warning says so.

If some uploads fail, the push ends with exit code 1, and the old files are kept. Run `push` again and it continues from there.

**There is no undo.** `deployer` keeps no copy of the files it replaces or deletes. Before the first push to a site that is already online, make a backup. To go back later, take the older version of your project and push again.

## Where the history is kept

To know what changed, `deployer` keeps a small history (the *state*) of each target, outside your project:

| Target | Where |
|---|---|
| SFTP | On the server, in the user's home: `~/.local/state/deployer/`. If the server does not tell where the home is, on your computer |
| FTP and local | On your computer: `%LOCALAPPDATA%\deployer\state\` on Windows, `~/.local/state/deployer/` on Linux (or `$XDG_STATE_HOME/deployer/`) |

When it is on your computer, the plan shows the warning `estado guardado só nesta máquina` ("state kept only on this machine"). From another computer, the next push would look like a first deploy: everything is sent again, and nothing is deleted.

**To deploy to FTP from more than one computer**, keep the state on the server with `state_dir`. Use a folder that the web server does not publish:

```json
"path": "/public_html",
"state_dir": "/deployer-state"
```

If your login only sees the site folder, do not set `state_dir`. Push from one computer, or ask the provider for a login that starts above it.

The history holds file names, sizes, dates and checksums, never passwords or content. Each target has its own folder there, with a list of what `deployer` had there after each of the last 5 deploys (`keep` changes that) and `deploys.log`, with one line per deploy, up to 200.

Your computer also keeps a cache of checksums in `%LOCALAPPDATA%\deployer\hash-cache\` on Windows, or `~/.cache/deployer/hash-cache/` on Linux (or `$XDG_CACHE_HOME/deployer/`). Deleting it is safe; the next plan just takes longer.

## Two people pushing at once

A push locks its target, and a second one stops with exit code 3 and says who is using it.

The lock is kept with the [history](#where-the-history-is-kept), so it only works between pushes that share the same history:

- With FTP or a local folder and no `state_dir`, it only sees pushes from your own computer.
- With [several projects](projects.md), a push locks all of its targets before sending anything.
- With different users, or a different `host`, `port` or `path`, each one has its own history and its own lock.

If a push dies, for example because its terminal was closed, the next one takes over by itself: after 3 minutes when both run on the same computer, after 30 when the dead one ran on another. To continue sooner, make sure the other push is really dead and run `deployer push --force-unlock`.
