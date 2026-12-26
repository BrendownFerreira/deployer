# deployer

Mirror a project folder to an SFTP server, an FTP/FTPS server or a local/network folder, sending only what changed.

`deployer` is a single static binary for Windows, Linux and macOS. It reads a `deployer.json` that lives next to your project, shows a plan of what it is about to do, and only then applies it.

- **Plan first.** `deployer plan` shows what would be uploaded, deleted and changed, and touches nothing. `deployer push` shows the same plan, asks, and applies it.
- **Safe deletes.** It deletes only files it uploaded earlier. Anything else on the server (`.env`, logs, user uploads) is left alone unless you pass `--mirror`.
- **Nothing extra in your project.** Deploy state is kept outside the project folder and outside the server's public folder (see [State](#state)).
- **Brings files back.** `deployer pull` fetches the backups, logs and uploads that a target declares, only what changed, and never overwrites a file you edited here (see [Bring files back](#bring-files-back-pull)).
- **No secrets in the config.** Passwords and key passphrases come from environment variables.
- **Machine-readable.** `--json` prints one JSON object per command ([format](docs/json-output.md)) and the exit codes are stable.

The `deployer` messages are in Portuguese. This documentation quotes them exactly as the binary prints them, with an English gloss where it helps.

## Install

Pick one of two ways.

### Download a release

Each [GitHub release](https://github.com/BrendownFerreira/deployer/releases) carries one archive per platform, plus `checksums.txt` (SHA-256):

| Platform | Archive |
|---|---|
| Windows x64 / ARM64 | `deployer_<version>_windows_amd64.zip` / `deployer_<version>_windows_arm64.zip` |
| Linux x64 / ARM64 | `deployer_<version>_linux_amd64.tar.gz` / `deployer_<version>_linux_arm64.tar.gz` |
| macOS Intel / Apple silicon | `deployer_<version>_darwin_amd64.tar.gz` / `deployer_<version>_darwin_arm64.tar.gz` |

`<version>` has no leading `v` (release tag `v1.0.0` gives `deployer_1.0.0_linux_amd64.tar.gz`). Every archive holds the `deployer` binary (`deployer.exe` on Windows), this README and the license. The release also lists `SKILL.md` (the [agent guide](#using-with-agents)) and `deployer.schema.json` (the [config schema](docs/schema.md)).

Verify the download, then put the binary on your `PATH`.

**Linux**

```sh
sha256sum --check --ignore-missing checksums.txt
tar -xzf deployer_<version>_linux_amd64.tar.gz deployer
sudo install -m 0755 deployer /usr/local/bin/deployer     # or: install -m 0755 deployer ~/.local/bin/deployer
deployer version
```

**macOS**

```sh
grep darwin_arm64 checksums.txt | shasum -a 256 -c
tar -xzf deployer_<version>_darwin_arm64.tar.gz deployer
sudo install -m 0755 deployer /usr/local/bin/deployer
deployer version
```

The binaries are not code-signed. If macOS refuses a file you downloaded with a browser, remove the quarantine flag with `xattr -d com.apple.quarantine deployer` after checking the checksum.

**Windows (PowerShell)**

```powershell
(Get-FileHash .\deployer_<version>_windows_amd64.zip -Algorithm SHA256).Hash.ToLower()   # compare with the line in checksums.txt
Expand-Archive .\deployer_<version>_windows_amd64.zip -DestinationPath "$env:LOCALAPPDATA\Programs\deployer" -Force
$bin  = "$env:LOCALAPPDATA\Programs\deployer"
$path = [Environment]::GetEnvironmentVariable("Path", "User")
if (($path -split ";") -notcontains $bin) { [Environment]::SetEnvironmentVariable("Path", "$path;$bin", "User") }
```

Open a new terminal (the change does not reach terminals that are already open) and run `deployer version`.

### `go install`

With Go 1.27.5 or newer:

```sh
go install github.com/BrendownFerreira/deployer/cmd/deployer@latest
```

The binary lands in `$(go env GOBIN)`, or `$(go env GOPATH)/bin` when `GOBIN` is unset; that folder must be on your `PATH`. Up to `v0.2.0`, a binary built this way reports its version as `dev` and never shows the [update notice](#update-notice-and-privacy); later versions report the version you installed.

### Beta releases

Tags with a suffix, such as `v0.2.0-beta.1`, are published as GitHub **pre-releases**: same archives, `checksums.txt`, `SKILL.md` and schema as a stable release, but they never become the "latest" release, so `go install ...@latest`, the download links above and the [update notice](#update-notice-and-privacy) keep pointing at the stable version. There is no beta newer than the stable `v0.2.0` right now, so the commands below install an older version until the next one is out.

A specific beta with `go install`:

```sh
go install github.com/BrendownFerreira/deployer/cmd/deployer@v0.2.0-beta.5
```

The newest beta, from its release archive (Linux x64 shown; change `linux_amd64` for your platform, then verify and install as in [Download a release](#download-a-release)):

```sh
tag=$(curl -fsSL https://api.github.com/repos/BrendownFerreira/deployer/releases | grep -o '"tag_name": *"v[^"]*-[^"]*"' | head -n 1 | grep -o 'v[^"]*')
echo "$tag"
curl -fsSLO "https://github.com/BrendownFerreira/deployer/releases/download/$tag/checksums.txt"
curl -fsSLO "https://github.com/BrendownFerreira/deployer/releases/download/$tag/deployer_${tag#v}_linux_amd64.tar.gz"
```

**Windows (PowerShell)**

```powershell
$releases = Invoke-RestMethod https://api.github.com/repos/BrendownFerreira/deployer/releases   # a variable first: Windows PowerShell 5.1 does not unroll the list in a pipe
$tag = ($releases | Where-Object { $_.prerelease } | Select-Object -First 1).tag_name
$zip = "deployer_$($tag.TrimStart('v'))_windows_amd64.zip"
Invoke-WebRequest "https://github.com/BrendownFerreira/deployer/releases/download/$tag/$zip" -OutFile $zip
Invoke-WebRequest "https://github.com/BrendownFerreira/deployer/releases/download/$tag/checksums.txt" -OutFile checksums.txt
```

Then check the hash and expand the zip as in [Download a release](#download-a-release). A beta binary does not warn about newer betas; once the stable release with the same number is out, the update notice shows it. To go back to stable, install the latest release again; read the [CHANGELOG](CHANGELOG.md) notes first, since some changes (for example `files`) are unsafe to downgrade from.

## Quick start

All commands run from the folder that holds `deployer.json` (use `-c <file>` for another path).

**1. Create a config.**

```sh
deployer init
```

This writes an example `deployer.json` (it refuses to overwrite an existing one unless you pass `--force`) with three sample targets: `prod` (SFTP), `hostinger` (FTP) and `nas` (local). Edit it: keep the targets you need, and set `host`, `user` and `path`. See [docs/examples](docs/examples) for Laravel, Node and static-site configs, and [docs/schema.md](docs/schema.md) for every field.

The steps below use the `prod` target.

**2. Provide secrets through the environment, never the file.**

```sh
export DEPLOY_KEY_PASS='...'      # PowerShell: $env:DEPLOY_KEY_PASS = '...'
```

The config only holds the *name* of the variable (`"passphrase_env": "DEPLOY_KEY_PASS"` for the key of `prod`; the `hostinger` target reads its password from `HOSTINGER_FTP_PASS` the same way). A key without a passphrase, or a key in the SSH agent, needs no variable.

**3. Validate.**

```console
$ deployer validate
deployer.json é válido (3 alvo(s): hostinger, nas, prod)
```

(`é válido (3 alvo(s): ...)` = "is valid (3 target(s): ...)".) An invalid file exits with code 2 and says what is wrong; the schema is strict, so a typo in a field name is an error. Besides the schema, `validate` compiles every `exclude` pattern and permission rule of every target, so an invalid glob, a relative value in `defaults` or a `!` rule in `permissions` fails here and not only at `plan`. A `local` target whose `path` is the `source` folder, is inside it or contains it is also an error, and so is a `pull` destination `to` that could never be written (reserved git names, names invalid on this system, the config file itself).

**4. Plan.** Nothing is changed.

```console
$ deployer plan prod
Plano para prod (primeiro deploy): enviar 2, apagar 0, chmod 0, pastas novas 1, pastas a remover 0, divergências 0, estrangeiros 0, sobrescritos não rastreados 0
Pastas novas (1):
  + css
Enviar (2):
  + css/app.css
  + index.html
```

(The first line reads: "Plan for prod (first deploy): upload 2, delete 0, chmod 0, new folders 1, folders to remove 0, drift 0, foreign 0, untracked overwritten 0".) Lists longer than 20 items are cut; add `-v` to see all of them. Warnings go to stderr, prefixed with `aviso:`.

Read the **delete**, **drift** and **untracked overwritten** sections before you push: they are the ones that change or remove something that already exists on the server.

**5. Push.**

```console
$ deployer push prod
...plan as above...
Aplicar? [s/N]
```

Answer `s`, `sim`, `y` or `yes` to apply; anything else cancels (exit 1). On success it ends with:

```
Concluído: 2 enviados, 0 apagados, 0 chmod, 0 falhas
```

(`Concluído` = "Done"; `enviados` = uploaded, `apagados` = deleted, `falhas` = failures.)

`--dry-run` makes `push` behave like `plan`. If nothing needs doing, `push` prints `Nada a fazer.` and exits 0 without asking, unless the target has remote hooks or `hooks.local.after` (and `--no-hooks` is not given). An upload that fails part-way does not corrupt anything: the saved state reflects only what succeeded, the exit code is 1, and the next `push` continues from there. Deletions wait too: when an upload fails, the old files stay until a push without upload failures (`<N> exclusões adiadas porque houve falha no envio`, "N deletions postponed"), except a file replaced by a folder of the same name or the opposite. `push --force-delete` deletes anyway, for example when the destination is full (that push still exits 1; the next one sends what was missing).

### Running without a terminal

| Situation | What happens |
|---|---|
| No TTY and no `--yes` | `push` fails (`push precisa de --yes quando não há terminal`) instead of waiting for an answer. Input redirected from `NUL` or `/dev/null` counts as no terminal |
| `--json` and no `--yes` | `push` fails (`push --json precisa de --yes`), because with `--json` the plan is not printed for a human to confirm. This applies when there is something to apply; an empty plan ends before the question, unless the target has remote hooks or `hooks.local.after` and `--no-hooks` is not given |
| `--yes` | Applies without asking; use it in scripts and CI |

`pull` follows the same rules when there is something to download or a command to run (`pull precisa de --yes quando não há terminal`, `pull --json precisa de --yes`); `pull --dry-run` never asks to download.

### Hooks, per-environment files and variables

On an SFTP target a deploy rarely ends at the upload: the service must restart, dependencies install, the production `.env` has to arrive. Three optional pieces cover that (full reference in [docs/schema.md](docs/schema.md)):

```json
"prod": {
  "type": "sftp", "host": "${DEPLOY_SSH_HOST}", "user": "root", "path": "/opt/app",
  "exclude": ["data/", "node_modules/", ".env"],
  "files": { ".env": "${SECRETS_DIR}/app.prod.env" },
  "hooks": {
    "local":  { "before": ["npm run build"] },
    "remote": { "after": ["npm ci --omit=dev", "rc-service app restart"] }
  }
}
```

- **`hooks`**: `local.before`, `local.after`, `remote.before`, `remote.after`, each a list of commands (`remote` is SFTP only). `local.before` runs before the source is scanned, so a build can feed the upload. The other hooks run after you confirm; `after` hooks run only when the upload had no failures, and the first command that exits non-zero stops the rest (exit 1). `plan` lists every command and runs none; `push` shows them in the confirmation question. `push --no-hooks` skips all of them (files still go). An empty plan with remote hooks or `hooks.local.after` still runs them (unless `--no-hooks`): "just restart the service" is a push with no changes.
- **`files`**: `"<destination>": "<local file>"` sends a file that lives outside `source` (and outside the repository) to a path under the target's `path`, with mode `600`. It is never deleted by `deployer`, not even with `--mirror`, and its content and local path never show up in the output, in `--json` or in the log.
- **`${VAR}`**: text fields (host, paths, `files` origins, hook commands...) and `port` (`"port": "${DEPLOY_SSH_PORT}"`) expand environment variables, so the file can be versioned without the server address or the secret's location. An undefined variable is a configuration error (exit 2), never an empty string. `$$` is a literal `$`; `$NAME` without braces is left to the shell. `validate` checks the syntax everywhere and, with `--target <name>`, also requires the variables `push` uses for that target (those used only in the `hooks` of a `pull` source are required by `pull`).

Hooks run arbitrary commands with the SSH user's rights. Read the commands in `plan` before every `push`, and do not add them to a config you do not trust. Values expanded inside hooks are shown as `***` in the command output.

### Trust

A `deployer.json` can run commands (`hooks`), let a server write files on this machine (`pull`), read files outside the project (`files`, `source`) and expand environment variables (`${VAR}`), so one you did not write (a cloned repository, a PR) must be reviewed first. A config is **sensitive** when it has any `hooks` command, any `files` entry, any `pull` source, `${VAR}` in `source` or a target field (not in `tls`), a non-empty `password_env`, a `key` on a network path (`//host/share`, Windows), a `source` outside the config's folder (symlinks resolved), or any `local` target (a path inside the project, such as `.git/hooks`, can also run code later).

- `plan`, `push` and `pull` (also with `--dry-run`) ask `Confiar neste deployer.json? [s/N]` before connecting or running anything. The summary shows the raw text of the config (variables are not expanded), including the server and path of each target it lists, each `pull` source as `server path → local destination` with its commands, and, for `files`, the local origin, which is shown nowhere else. `--yes` does not count as trust.
- Without a terminal, or with `--json`, they fail with exit 2, with an error that contains `deployer.json não confiável: revise-o e rode deployer trust -c "<path>"` (the full message starts with `config: `).
- `deployer trust [-c file] [--json]` records trust without asking: running it is the decision. On a config that is not sensitive it prints `nada a confiar` and records nothing. With `--json` it prints `{format, command, config, sha256, sensitive}`.
- Trust is kept in `trust.json` in the state folder, per absolute path, with the sha256 of the whole file (CRLF normalized). Any edit asks again.
- In CI, run `deployer trust` only in pipelines that run code you already reviewed (after the merge), never in pipelines triggered by pull requests from others: there the config is the author's, and `trust` would approve it.
- `validate` and `explain` never ask. Treat a third-party `deployer.json` like a script: read it before you trust it.
- Upgrading from v0.1.0: configs that use these features, and every config with a `local` target, ask for trust once. Read the [upgrade notes](CHANGELOG.md#020---2026-12-22) first.

What trust does not cover:
- A plain `host` (no `${}`) still receives the project files: check where you push.
- Scripts that a trusted hook calls can change without a new prompt.
- `files` origins are checked by path, not by content.

### Bring files back (pull)

`push` goes from your machine to the server; `pull` is the way back, for database dumps, archives, logs and uploads. A target declares named **sources** under `pull`, and `pull` fetches only what those declare (full field reference in [docs/schema.md](docs/schema.md#pull)):

```json
"pull": {
  "database": { "path": "storage/app/private/backups/database", "latest": 1 },
  "files":    { "path": "storage/app/private/backups/system", "latest": 1 },
  "logs":     { "path": "storage/logs", "to": "storage/logs/prod", "exclude": [".gitignore"] },
  "dump": {
    "path": "storage/app/dump",
    "hooks": {
      "remote": {
        "before": ["umask 077; rm -rf storage/app/dump && mkdir -p storage/app/dump && ./scripts/dump.sh > storage/app/dump/parcial && mv storage/app/dump/parcial storage/app/dump/banco-$(date +%F-%H%M).sql.gz"],
        "after": ["rm -rf storage/app/dump"]
      }
    }
  }
}
```

`path` is relative to the target's `path` on the server; `to` is relative to the folder of `deployer.json` and defaults to `path`; `latest` keeps only the N newest files; `exclude` works as in `push`, relative to the source.

| Command | What it does |
|---|---|
| `deployer pull prod` | Every source |
| `deployer pull prod database logs` | Only those |
| `deployer pull prod logs/laravel.log` | One file or subfolder of a source, ignoring `latest`. Not for a source with `hooks`: ask for the whole source |
| `--dry-run` | Lists and classifies; downloads nothing, runs nothing and records nothing about the files |
| `--yes` | No question. Required without a terminal or with `--json` when there is something to download or run |
| `--all` | Ignores `latest` |
| `--force` | Overwrites the conflicts the plan showed, and the files it was going to compare when they turn out different; you must write at least one source on the command line |
| `--accept-new-host`, `-c`, `--json`, `-v` | As in `push` |

The command line only narrows what the config declares: a path is matched against the server's listing, never appended to a server path. `pull prod` asks `Baixar? [s/N]` ("Download?") after a plan like this:

```
database: db -> db (1 de 2; --all mostra todos)
  + 2.sql  2 B  23/12/2026 09:30
logs: logs -> prod/logs (2 de 2)
  + laravel.log  3 B  23/12/2026 09:30
  ! queue.log  7 B  existe aqui, sem registro e com outro tamanho; --force sobrescreve
A baixar: 2 arquivos, 5 B. Conflitos: 1
```

(`de` = "of", `--all mostra todos` = "--all shows all", `existe aqui, sem registro e com outro tamanho` = "exists here, not recorded, different size", `A baixar` = "To download".) It ends with `Concluído: 2 baixados (5 B), 0 em dia, 1 falha` ("Done: 2 downloaded, 0 up to date, 1 failure"), or `Interrompido:` instead of `Concluído:` when the command stopped midway (network, local disk, Ctrl-C).

**What it downloads.** `pull` records, outside the project (folder `pull/` of this machine's [state folder](#state)), what it brought from each source, so running it again fetches only what changed on the server, including a log that grows every day. A file you changed here is a **conflict** and is left alone. A file that exists here without a matching record but has the same size as on the server is downloaded and compared: identical, it is only recorded; different, it is a conflict. `--force` overwrites the conflicts that the plan showed, and the files it was going to compare (not a folder or link in the way of a file). A file you have not touched here is replaced by the server's file of the same name, even if that one is smaller or empty; the plan says so (`substitui o daqui (27 B)`, "replaces the one here"). `pull` never deletes anything here, not even what the server's retention already removed there; use `hooks.local.after` if you want that cleanup. On a server that gives no modification times (some FTP servers), changes are detected by size only and `latest` is an error: name the file or use `--all`. The record holds the names, sizes and dates of what was brought, is never cleaned up on its own and can be deleted: the next `pull` compares again, and a file that changed size on the server becomes a conflict. To see older backups: `deployer pull prod database --all --dry-run`, then `deployer pull prod database/<name>`.

**Hooks.** Each source can have its own `hooks` (same shape as the target's; `remote` is SFTP only). The target's `hooks`, `files` and `permissions` are not used. The order is: `local.before`, `remote.before` (both after you confirm; if there was a `before`, the source is listed again), download, record, `remote.after`, `local.after`. The `after` hooks run only when everything asked from that source arrived whole: any failure, conflict, refused name, skipped link, file that grew during the copy, or anything new or changed in the source since it was listed (it is listed again right before them: `a origem mudou no servidor durante a cópia; rode de novo`) leaves them unrun, with a warning naming the command (`não rodou [remoto] depois: ...; pode ter sobrado arquivo no servidor`) and exit code 1. A source with a `before` whose plan already shows a conflict or a refused file is skipped entirely, with no command run (`origem <name> pulada: resolva os conflitos antes; nenhum comando rodou`). A source that cannot be read (`falha (source) ...`) runs no command either, and its `after` is named by the `não rodou` warning. A conflict that appears only after `before` is not covered by `--force`. A small window remains between that last listing and the command, and in a folder that never stops changing the `after` may never run: have a `before` move the folder aside and point the source at the new name. If an `after` deletes or empties the original, put the date in the file name: with a fixed name, the next `pull` replaces the only copy left, the one here. Write the dump under another name and rename it at the end, as above: a dump still being written looks just like a growing log. While a `push` holds the lock, asking for a source with remote commands makes `pull` exit 3 (not with `--dry-run`); otherwise it only warns, as it does for an abandoned lock.

**What comes back must not go out again.** Every file and folder that `pull` would create inside `source` must be excluded from the `push` of **all** targets; otherwise nothing is downloaded or run (exit 2), with the lines to add:

```
erro: o próximo push para "prod" enviaria o que veio do servidor; acrescente ao exclude do deployer.json:
  "/db/"
  "/prod/logs/"
excluir do push não apaga nada no servidor
```

(The next push to "prod" would send what came from the server; add these to `exclude`. Excluding deletes nothing on the server.) If the problem only shows up after a `before` hook, that source fails instead (exit 1). For a destination outside `source` there is nothing to add. Only `exclude` is checked: a `files` entry (of any target) whose local origin is inside the `to` of a source sends what came from the server on the next `push`.

**Git.** When git does not ignore something that would be downloaded, `pull` warns with the `.gitignore` line (`o git não ignora o que vem do servidor`). It is a warning, not a block. For a source that only a `before` hook creates, the plan and `--dry-run` cannot check it: the warning comes during the run, when the file is about to be written, so add its `to` to `.gitignore` beforehand. `não deu para conferir o .gitignore` means git did not answer, typically because it refuses the repository (folder owned by someone else without `safe.directory`, invalid `.git/config`); `git status` in the folder shows why.

**The server is untrusted input.** Names that could escape the destination or reach git are refused and listed, never renamed: `.git` (and the short names Windows gives it), a file called `HEAD`, names too long for this system, names that differ only in letter case or invisible characters, repeated names, and on Windows also a trailing dot or space and `<>"|?*` or control characters. A destination outside the project folder, the project folder itself, `.git` or `deployer.json` is refused, as is one that goes through a junction or a link leaving the project. Links and special files in the source are skipped with a warning (20 per source and a line with the rest; `-v` lists them all); asking for one by name is an error, so ask for the real file. Names from the server never reach a command. Files are written through a temporary file, mode `0600` (folders `0700`).

## How it works

### Excluding files

`exclude` takes gitignore-style patterns relative to `source`: `dir/` matches folders, `*` and `**` work, `!pattern` re-includes. A target's `exclude` is added to the root one. Full rules are in [docs/schema.md](docs/schema.md#exclude-semantics).

The rule that matters most: **an excluded path is neither uploaded nor ever deleted or overwritten on the server.** That is why `.env`, logs, caches and user uploads survive a deploy. Always excluded: `.git/`, the `deployer.json` at the root of `source` (a `deployer.json` in a subfolder is a normal file), and the config file given with `-c` when it lives inside `source`. `deployer explain <path>` tells you whether a path is excluded, by which pattern, and what its final permission is.

### Deletion only of what it owns

After a deploy, `deployer` records every file it uploaded. On the next deploy it deletes only files that it uploaded before and that no longer exist in your source. Files that are on the server but unknown to it (**foreign** files) are listed in the plan and left alone.

If the source has no files at all (for example, a build that failed quietly) and the push would delete something, `push` refuses with exit 1 and `plan` warns. If emptying the destination is what you want, pass `push --allow-empty`.

`push --mirror` also deletes the foreign files, so the server ends up identical to the source apart from excluded paths. Use it deliberately, and read the plan first.

`push --mirror` needs to know whether the state folder sits inside the target folder, so it never deletes its own manifests. When it cannot tell (typically one of `path` and `state_dir` is relative and the server does not report a home folder), it refuses with a configuration error (exit 2). **Write absolute paths for `path` and `state_dir`** on `sftp` and `ftp` targets.

Where paths are resolved:

| Target type | A relative `path` / `state_dir` is relative to |
|---|---|
| `local` | the folder that holds `deployer.json` |
| `sftp`, `ftp` | the login directory of the server |

`source` is always relative to the folder that holds `deployer.json`.

### State

State is what lets the next deploy be incremental and safe. It is kept **outside** your project, and by default never in the server's web root:

| Target | Default location of the state |
|---|---|
| `sftp` | On the server: `~/.local/state/deployer/<target-id>/` in the login's home |
| `ftp`, `local` (and `sftp` without a usable home) | On your machine: Windows `%LOCALAPPDATA%\deployer\state\`, macOS `~/Library/Application Support/deployer/state/`, Linux `$XDG_STATE_HOME/deployer/` (default `~/.local/state/deployer/`) |
| any, with `state_dir` set | The `state_dir` folder, on the target |

`plan` warns `estado guardado só nesta máquina` ("state stored only on this machine") when the state is local: another machine would see no history, treat the deploy as a first deploy (re-upload everything, delete nothing unless `--mirror`). To share one FTP target between several machines, set `state_dir` to a folder on the server **outside** the public root.

Each target gets its own `<target-id>` subfolder (a short hash of type, host, port, path and user, so two accounts on the same host and folder never share state). Inside: the last `keep` manifests (default 5, `manifest-<timestamp>.json`), `deploys.log` (one JSON line per deploy, last 200 kept) and a `lock` file that exists only during a push. A second `push` on the same target exits with code 3. The push renews its lock every minute, so a long push keeps it. A lock not renewed for 30 minutes counts as abandoned: `plan` says so, and `push` takes it over by itself with the warning `assumindo lock anterior (...)` ("taking over the previous lock"). `push --force-unlock` is only needed for a younger lock; use it only when you know the other push is dead (if it is alive, it notices within about a minute, stops with exit 1 and does not record its state).

A small hash cache for the source files lives in your user cache folder (`<cache>/deployer/hash-cache/`). It is disposable: deleting it only makes the next `plan` slower.

### Drift

When a file `deployer` uploaded has changed or vanished on the server since, the plan lists it under **Divergências** and the next push overwrites it. The same list also holds an entry whose mode was changed by hand (the push sets it back). A folder replaced by a symlink (or, on Windows, a junction) on the server is not in it, because it is not overwritten: nothing below it is sent, and a warning says so (`é um link no destino; nada abaixo dela será enviado`). SFTP and local targets compare size and modification time. FTP uses the modification time only when the server offers `MLST`/`MLSD` (`MDTM` is not used); otherwise it compares **size only**, and `plan` warns (`a detecção de divergência neste alvo é só por tamanho (sem data de modificação)`).

### Safe uploads

Each file is written as `<name>.<random>.deployer-tmp` and renamed into place, so a web server never serves half a file. `push` also ignores such temporary files in `source` (an interrupted `pull` can leave one behind). A temporary file left behind by an interrupted push is an orphan: `plan` warns `temporários órfãos no destino: <N>` ("orphan temporary files on the destination"), and every `push` deletes them before uploading, with or without `--mirror`. If an FTP server refuses to rename over an existing file, `deployer` deletes the old file and renames right after; that short window is not atomic and is reported as the warning `rename não atômico: <path>`. A `source` or a local `path` that is itself a symlink or junction is followed; symlinks inside the source are skipped with a warning. Two paths that differ only in letter case (`A.txt`, `a.txt`) are an error, because the server may not tell them apart.

## Targets and authentication

Credentials never go in `deployer.json`. The schema has no field for a password or a passphrase, only `password_env` and `passphrase_env`, which name an environment variable.

### SFTP

Authentication is tried in this order:

1. `key`: the private key in `deployer.json` (`~` is expanded). If the key is encrypted, its passphrase comes from the variable named by `passphrase_env`; if that variable is missing, the key is skipped with a warning.
2. `DEPLOYER_SSH_KEY`: an environment variable holding the path of a private key. An encrypted key here also takes its passphrase from `passphrase_env`.
3. The SSH agent: `SSH_AUTH_SOCK` on Linux and macOS, the OpenSSH Agent pipe on Windows.
4. Default keys in `~/.ssh/`: `id_ed25519`, `id_ecdsa`, `id_rsa` (only those that need no passphrase).
5. A password from the variable named by `password_env`.

With an agent or a default key, `host`, `user` and `path` are enough.

**Host keys.** The server key is checked against `~/.ssh/known_hosts`. An unknown host fails with the key fingerprint:

```
host example.com não está no known_hosts (chave SHA256:...); confira a impressão digital e use --accept-new-host para confiar nele
```

("host is not in known_hosts (key ...); check the fingerprint and use --accept-new-host to trust it"). Check the fingerprint with the server's owner, then run `deployer push <target> --accept-new-host` once; it records the key and carries on, like OpenSSH's `StrictHostKeyChecking=accept-new`. `plan` has no `--accept-new-host`: to trust the host without pushing, run `deployer push <target> --dry-run --accept-new-host`, which records the key and only shows the plan. A *changed* key is always an error. There is no option that skips the check.

### FTP and FTPS

| `tls` | Meaning | Default port |
|---|---|---|
| `explicit` (default) | Plain connection upgraded with `AUTH TLS` (FTPES) | 21 |
| `implicit` | TLS from the first byte (FTPS) | 990 |
| `none` | No encryption | 21 |

A `port` in the config always wins over these defaults. With `"tls": "none"` the username, password and files cross the network in clear text, so every run prints the warning `tls none: usuário, senha e arquivos trafegam sem criptografia em <host:port>`. Use `none` only on a network you trust.

FTP specifics: concurrency defaults to 4 (each worker has its own connection); change detection falls back to size-only when the server does not offer `MLST`/`MLSD` (see [Drift](#drift)); and permissions are applied with `SITE CHMOD`. If the server rejects `SITE CHMOD`, `deployer` stops trying for that target, continues the upload, and warns once (`SITE CHMOD recusado pelo servidor (<code>): as permissões não serão aplicadas neste alvo`). The modes that were not applied are not recorded as applied, so the next push tries them again.

The FTP root is usually the web root itself, so state is never written to an FTP server unless you set `state_dir` to a folder outside it.

### Local

`"type": "local"` copies to a folder on this machine or a mounted/network path (for example `//nas/sites/app` or `D:\sites\app`). No credentials are involved. On Windows there are no Unix permission bits, so permission rules are not applied there.

The `path` of a local target must not be the `source` folder, sit inside it, or contain it (a target inside the source would grow by one level on every push; one that contains it would be wiped by `--mirror`). `deployer` refuses such a config with exit code 2. On Windows and macOS the comparison ignores letter case.

On Windows, a local target refuses to write, create or delete through a path with a segment ending in a dot or a space, including its `path` and `state_dir`: a `push` with those fields written that way fails entirely.

## Permissions

Unix modes on the server are set by `permissions`, never by the source files (Windows has no execute bit, so the source cannot decide).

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

- A value is either relative like `chmod` (`g+w`, `+x`, `o-r`), applied on top of the current value, or octal (`"0640"`), which replaces it. `{ "dir": ..., "file": ... }` gives folders and files different values.
- Order of evaluation: `defaults`, then the preset, then `rules` in the order written; root before target. The result can be read straight from the file.
- Preset `laravel`: `g+w` on `storage/`, `bootstrap/cache/` and everything under them, `+x` on `artisan`.
- Rules are kept honest: when a rule changes, `plan` shows a **chmod** action even though no file changed, and a mode changed by hand on the server shows up as drift and is corrected by the next push.
- Excluded files are never touched. Ownership (`chown`) is out of scope.

Use `deployer explain <path>` (add `--target <name>` to include that target's rules) to see the rule chain that produced a mode:

```console
$ deployer explain css/ --target prod
css
  incluído
  permissão:
    defaults                                0755     -> 0755
  modo final: 0755
```

(`incluído` = "included"; `permissão` = "permission"; `modo final` = "final mode".)

## Troubleshooting

| Symptom | What it means |
|---|---|
| `aviso: manifesto <file>: ...; tratado como primeiro deploy` | The newest manifest of the target cannot be read (for example a truncated file). It is ignored with this warning and the plan is a first deploy: everything is re-uploaded and nothing is deleted unless you pass `--mirror`. The next push writes a new manifest |
| `aviso: lock abandonado (...)` on `plan` | A push died and its lock was last renewed more than 30 minutes ago. The next `push` takes the lock over by itself |
| `aviso: temporários órfãos no destino: <N>` | An earlier push was interrupted mid-upload. The next `push` deletes those files |
| `aviso: a conexão com o servidor caiu e foi refeita` | The SFTP connection dropped and was reopened; the push went on. Nothing to do |
| `a conexão caiu e não deu para refazer` | The server stayed unreachable for a minute. Run `push` again when it is back; if the lock was left behind, wait 30 minutes or use `--force-unlock` |
| `outro push assumiu o lock deste alvo` | Someone used `--force-unlock` while this push was running, or the lock file was deleted. This push stopped in the middle: run `plan` to see where the destination stands |
| exit code 3 | Another push is running on the target; the message says which machine and since when |

## Known limitations

- **Case-only renames on case-sensitive servers.** Renaming `Foo.txt` to `foo.txt` uploads `foo.txt` but never deletes `Foo.txt`, because on a case-insensitive destination (Windows, macOS, many FTP servers) both names are the same file and deleting one would delete the other. On a Linux server the old name stays; delete it by hand.
- **SFTP account without a writable home.** By default the state of an SFTP target lives in the login's home (`~/.local/state/deployer/`). On a chrooted account whose home cannot be written, set `state_dir` to a folder the account can write.
- **A frozen server takes a while to notice.** With no answer at all, SFTP gives up on the connection in under 2 minutes (and then tries to reconnect for 1 more) and FTP in about 2 and a half. The first Ctrl-C waits for that; a second one exits at once and may leave the lock behind, which the next push takes over after 30 minutes.
- **FTP does not resume.** A dropped FTP connection fails the file being sent; the others go on over a new connection, and the next push sends what is missing.
- **Lock on FTP with `state_dir`.** FTP has no exclusive file creation, so the lock is written and checked again 2 seconds later, and renewing it uses one connection besides the `concurrency` ones. By default the state of an FTP target is on your machine, where this does not apply.
- **`push --json` needs `--yes`.** Without it, `push --json` exits 1 whenever there is something to apply, because the plan is not shown for a person to confirm.
- **`pull` cannot tell a dump still being written from a growing log.** The generator should write under another name and rename at the end.
- **Two `pull` runs on the same target at once are not coordinated.** One may delete the dump the other is downloading, and that one exits 1.
- **FTP folders without read permission may look empty** to `pull`; the warning says `vazia ou sem permissão` ("empty or without permission").
- **On FTP without modification times**, `pull` does not notice a file replaced by another of the same size: delete the local copy and run it again.
- **An SFTP server that returns fewer bytes per block than asked** is not served by the fast read: the file fails, it is never left incomplete.
- **A killed `pull` may leave a `*.deployer-tmp` file** in the destination.
- **A destination that goes through a junction, or a link leaving the folder of `deployer.json`, is refused** by `pull`.

## Using with agents

`deployer` ships a short usage guide for coding agents: how to validate, plan, show the user the deletions and drift before pushing, read the exit codes, bring files back with `pull` without forcing over local changes, and never write a secret into the config. It is embedded in the binary, so the installed guide always matches the binary that installed it.

```sh
deployer skill install                 # into ~/.claude/skills/deployer/SKILL.md
deployer skill install --dir <skills-root>   # a different tool's skills folder; creates <skills-root>/deployer/
deployer skill install --project       # the skills folder of the current project
deployer skill show                    # print the guide to stdout instead
```

`--dir` and `--project` cannot be combined. Installing again overwrites only that one file. The installed file records the `deployer` version that wrote it; when the binary is newer than the guide installed in the default folder, commands warn (`skill do deployer desatualizada (v<x>); rode: deployer skill install`, "deployer skill is out of date; run: ...") and tell you to install again. When neither the default folder nor the project has the guide, `plan --json` and `validate --json` add a warning that recommends it (not in CI). The same file, stamped with that release's version, is also published as `SKILL.md` on each release.

For agents and scripts, the useful parts are `--json` and the exit codes. See [docs/json-output.md](docs/json-output.md).

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Success |
| 1 | Error (network, login, a push that had failures, cancelled). In `pull` also: a path missing on the server, a conflict or a refused name, a failed file or hook, an `after` hook that could not run |
| 2 | Configuration or usage error. In `pull` also: unknown source, config not trusted, a destination that `push` would send back |
| 3 | Target in use: another push holds the lock. In `pull`, only when a requested source has remote hooks |

## Update notice and privacy

When you run `plan`, `push` or `pull` (and `validate`, only when the config has a key this version does not know), `deployer` checks in the background whether a newer release exists, and prints one line to stderr after the command finishes:

```
deployer v1.4.0 disponível (você usa v1.2.0): https://github.com/BrendownFerreira/deployer/releases/tag/v1.4.0
```

("v1.4.0 available (you use v1.2.0)".) With `--json` it is the `update` field of the report instead. `deployer` never updates itself: the notice carries the link, and you update by hand.

What the check does, exactly:

- **What is sent:** one `GET` to `https://api.github.com/repos/BrendownFerreira/deployer/releases/latest` with the header `User-Agent: deployer/<version>`. Nothing about your project, your targets or your files is sent. Like any HTTPS request, GitHub also sees your IP address.
- **How often:** a successful answer is cached for 24 hours, so the request is made at most once a day. The cache file is `<user cache folder>/deployer/update.json` (Windows `%LocalAppData%\deployer\`, macOS `~/Library/Caches/deployer/`, Linux `$XDG_CACHE_HOME/deployer/` or `~/.cache/deployer/`).
- **It never gets in the way:** it runs alongside the command, is capped at 2 seconds, and any failure is ignored silently. It never changes the exit code, and the notice is only shown when the command succeeded, or when `plan`, `push`, `pull` or `validate` refused a config with a key this version does not know.
- **When it is skipped:** `DEPLOYER_NO_UPDATE_CHECK=1` is set, the variable `CI` is set (any value), or the binary has no version (`deployer version` prints `dev`).
- **Turn it off:** `export DEPLOYER_NO_UPDATE_CHECK=1` (PowerShell: `$env:DEPLOYER_NO_UPDATE_CHECK = "1"`; put it in your profile to make it permanent).

`deployer version --check` is the explicit version of this: it asks GitHub right now, ignoring the cache and those skip rules, and prints `atualizado` ("up to date") or the notice. A binary that has no version prints the latest release instead.

## Documentation

- [docs/schema.md](docs/schema.md): every `deployer.json` field, defaults and the exclude rules
- [docs/json-output.md](docs/json-output.md): the `--json` report, field by field, and exit codes
- [docs/examples](docs/examples): Laravel, Node, static-site and Node-with-hooks configs
- [docs/design.md](docs/design.md), [docs/design-hooks.md](docs/design-hooks.md), [docs/design-pull.md](docs/design-pull.md): design notes (in Portuguese)
- [CHANGELOG.md](CHANGELOG.md)

## License

GNU General Public License v3.0 only. See [LICENSE](LICENSE).

SPDX-License-Identifier: GPL-3.0-only
