# deployer

Mirror a project folder to an SFTP server, an FTP/FTPS server or a local/network folder, sending only what changed.

`deployer` is a single static binary for Windows, Linux and macOS. It reads a `deployer.json` that lives next to your project, shows a plan of what it is about to do, and only then applies it.

- **Plan first.** `deployer plan` shows what would be uploaded, deleted and changed, and touches nothing. `deployer push` shows the same plan, asks, and applies it.
- **Safe deletes.** It deletes only files it uploaded earlier. Anything else on the server (`.env`, logs, user uploads) is left alone unless you pass `--mirror`.
- **Nothing extra in your project.** Deploy state is kept outside the project folder and outside the server's public folder (see [State](#state)).
- **No secrets in the config.** Passwords and key passphrases come from environment variables.
- **Machine-readable.** `--json` prints one JSON object per command ([format](docs/json-output.md)) and the exit codes are stable.

The `deployer` messages are in Portuguese. This documentation quotes them exactly as the binary prints them, with an English gloss where it helps.

## Install

Pick one of two ways.

### Download a release

Each [GitHub release](https://github.com/Br3n0k/deployer/releases) carries one archive per platform, plus `checksums.txt` (SHA-256):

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
Expand-Archive .\deployer_<version>_windows_amd64.zip -DestinationPath "$env:LOCALAPPDATA\Programs\deployer"
$bin  = "$env:LOCALAPPDATA\Programs\deployer"
$path = [Environment]::GetEnvironmentVariable("Path", "User")
if (($path -split ";") -notcontains $bin) { [Environment]::SetEnvironmentVariable("Path", "$path;$bin", "User") }
```

Open a new terminal (the change does not reach terminals that are already open) and run `deployer version`.

### `go install`

With Go 1.27.4 or newer:

```sh
go install github.com/Br3n0k/deployer/cmd/deployer@latest
```

The binary lands in `$(go env GOBIN)`, or `$(go env GOPATH)/bin` when `GOBIN` is unset; that folder must be on your `PATH`. A binary built this way reports its version as `dev`, so the [update notice](#update-notice-and-privacy) never shows for it.

## Quick start

All commands run from the folder that holds `deployer.json` (use `-c <file>` for another path).

**1. Create a config.**

```sh
deployer init
```

This writes an example `deployer.json` (it refuses to overwrite an existing one unless you pass `--force`) with three sample targets: `prod` (SFTP), `hostinger` (FTP) and `nas` (local). Edit it: keep the targets you need, and set `host`, `user` and `path`. See [docs/examples](docs/examples) for Laravel, Node and static-site configs, and [docs/schema.md](docs/schema.md) for every field.

**2. Provide secrets through the environment, never the file.**

```sh
export HOSTINGER_FTP_PASS='...'      # PowerShell: $env:HOSTINGER_FTP_PASS = '...'
```

The config only holds the *name* of the variable (`"password_env": "HOSTINGER_FTP_PASS"`).

**3. Validate.**

```console
$ deployer validate
deployer.json é válido (3 alvo(s): hostinger, nas, prod)
```

(`é válido (3 alvo(s): ...)` = "is valid (3 target(s): ...)".) An invalid file exits with code 2 and says which field is wrong; the schema is strict, so a typo in a field name is an error.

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

`--dry-run` makes `push` behave like `plan`. If nothing needs doing, `push` prints `Nada a fazer.` and exits 0 without asking. An upload that fails part-way does not corrupt anything: the saved state reflects only what succeeded, the exit code is 1, and the next `push` continues from there.

### Running without a terminal

| Situation | What happens |
|---|---|
| No TTY and no `--yes` | `push` fails (`push precisa de --yes quando não há terminal`) instead of waiting for an answer |
| `--json` and no `--yes` | `push` fails (`push --json precisa de --yes`), because with `--json` the plan is not printed for a human to confirm. This applies when there is something to apply; an empty plan ends before the question |
| `--yes` | Applies without asking; use it in scripts and CI |

## How it works

### Excluding files

`exclude` takes gitignore-style patterns relative to `source`: `dir/` matches folders, `*` and `**` work, `!pattern` re-includes. A target's `exclude` is added to the root one. Full rules are in [docs/schema.md](docs/schema.md#exclude-semantics).

The rule that matters most: **an excluded path is neither uploaded nor ever deleted or overwritten on the server.** That is why `.env`, logs, caches and user uploads survive a deploy. `deployer.json` and `.git/` are always excluded. `deployer explain <path>` tells you whether a path is excluded, by which pattern, and what its final permission is.

### Deletion only of what it owns

After a deploy, `deployer` records every file it uploaded. On the next deploy it deletes only files that it uploaded before and that no longer exist in your source. Files that are on the server but unknown to it (**foreign** files) are listed in the plan and left alone.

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

`plan` warns `estado guardado só nesta máquina` ("state stored only on this machine") when the state is local: another machine would see no history, treat the deploy as a first deploy (re-upload everything, delete nothing). To share one FTP target between several machines, set `state_dir` to a folder on the server **outside** the public root.

Each target gets its own `<target-id>` subfolder (a short hash of type, host, port and path). Inside: the last `keep` manifests (default 5, `manifest-<timestamp>.json`), `deploys.log` (one JSON line per deploy, last 200 kept) and a `lock` file that exists only during a push. A second `push` on the same target exits with code 3; a lock older than 30 minutes counts as abandoned and `plan` says so. `push --force-unlock` takes over a lock; use it only when you know the other push is dead.

A small hash cache for the source files lives in your user cache folder (`<cache>/deployer/hash-cache/`). It is disposable: deleting it only makes the next `plan` slower.

### Drift

When a file `deployer` uploaded has changed or vanished on the server since, the plan lists it under **Divergências** and the next push overwrites it. SFTP and local targets compare size and modification time. FTP uses `MLSD`/`MDTM` when the server offers it; otherwise it compares **size only**, and `plan` warns (`a detecção de divergência neste alvo é só por tamanho (sem data de modificação)`).

### Safe uploads

Each file is written as `<name>.deployer-tmp` and renamed into place, so a web server never serves half a file. If an FTP server refuses to rename over an existing file, `deployer` deletes the old file and renames right after; that short window is not atomic and is reported as the warning `rename não atômico: <path>`. Symlinks in the source are skipped with a warning. Two paths that differ only in letter case (`A.txt`, `a.txt`) are an error, because the server may not tell them apart.

## Targets and authentication

Credentials never go in `deployer.json`. The schema has no field for a password or a passphrase, only `password_env` and `passphrase_env`, which name an environment variable.

### SFTP

Authentication is tried in this order:

1. `key`: the private key in `deployer.json` (`~` is expanded). If the key is encrypted, its passphrase comes from the variable named by `passphrase_env`; if that variable is missing, the key is skipped with a warning.
2. `DEPLOYER_SSH_KEY`: an environment variable holding the path of a private key.
3. The SSH agent: `SSH_AUTH_SOCK` on Linux and macOS, the OpenSSH Agent pipe on Windows.
4. Default keys in `~/.ssh/`: `id_ed25519`, `id_ecdsa`, `id_rsa` (only those that need no passphrase).
5. A password from the variable named by `password_env`.

With an agent or a default key, `host`, `user` and `path` are enough.

**Host keys.** The server key is checked against `~/.ssh/known_hosts`. An unknown host fails with the key fingerprint:

```
host example.com não está no known_hosts (chave SHA256:...); confira a impressão digital e use --accept-new-host para confiar nele
```

("host is not in known_hosts (key ...); check the fingerprint and use --accept-new-host to trust it"). Check the fingerprint with the server's owner, then run `deployer push <target> --accept-new-host` once; it records the key and carries on, like OpenSSH's `StrictHostKeyChecking=accept-new`. A *changed* key is always an error. There is no option that skips the check.

### FTP and FTPS

| `tls` | Meaning | Default port |
|---|---|---|
| `explicit` (default) | Plain connection upgraded with `AUTH TLS` (FTPES) | 21 |
| `implicit` | TLS from the first byte (FTPS) | 990 |
| `none` | No encryption | 21 |

A `port` in the config always wins over these defaults. With `"tls": "none"` the username, password and files cross the network in clear text, so every run prints the warning `tls none: usuário, senha e arquivos trafegam sem criptografia em <host:port>`. Use `none` only on a network you trust.

FTP specifics: concurrency defaults to 4 (each worker has its own connection); change detection falls back to size-only when the server does not offer `MLST`/`MLSD` (see [Drift](#drift)); and permissions are applied with `SITE CHMOD`. If the server rejects `SITE CHMOD`, `deployer` stops trying for that target, continues the upload, and warns once (`SITE CHMOD recusado pelo servidor (<code>): as permissões não serão aplicadas neste alvo`).

The FTP root is usually the web root itself, so state is never written to an FTP server unless you set `state_dir` to a folder outside it.

### Local

`"type": "local"` copies to a folder on this machine or a mounted/network path (for example `//nas/sites/app` or `D:\sites\app`). No credentials are involved. On Windows there are no Unix permission bits, so permission rules are not applied there.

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
$ deployer explain css/ --target demo
css
  incluído
  permissão:
    defaults                                0755     -> 0755
  modo final: 0755
```

(`incluído` = "included"; `permissão` = "permission"; `modo final` = "final mode".)

## Using with agents

`deployer` ships a short usage guide for coding agents: how to validate, plan, show the user the deletions and drift before pushing, read the exit codes, and never write a secret into the config. It is embedded in the binary, so the installed guide always matches the binary that installed it.

```sh
deployer skill install                 # into ~/.claude/skills/deployer/SKILL.md
deployer skill install --dir <skills-root>   # a different tool's skills folder; creates <skills-root>/deployer/
deployer skill install --project       # the skills folder of the current project
deployer skill show                    # print the guide to stdout instead
```

`--dir` and `--project` cannot be combined. Installing again overwrites only that one file. The installed file records the `deployer` version that wrote it; when the binary is newer than the guide installed in the default folder, commands warn (`skill do deployer desatualizada (v<x>); rode: deployer skill install`, "deployer skill is out of date; run: ...") and tell you to install again. The same file is also published as `SKILL.md` on each release.

For agents and scripts, the useful parts are `--json` and the exit codes. See [docs/json-output.md](docs/json-output.md).

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Success |
| 1 | Error (network, login, a push that had failures, cancelled) |
| 2 | Configuration or usage error |
| 3 | Target in use: another push holds the lock |

## Update notice and privacy

When you run `plan` or `push`, `deployer` checks in the background whether a newer release exists, and prints one line to stderr after the command finishes:

```
deployer v1.4.0 disponível (você usa v1.2.0): https://github.com/Br3n0k/deployer/releases/tag/v1.4.0
```

("v1.4.0 available (you use v1.2.0)".) With `--json` it is the `update` field of the report instead. `deployer` never updates itself: the notice carries the link, and you update by hand.

What the check does, exactly:

- **What is sent:** one `GET` to `https://api.github.com/repos/Br3n0k/deployer/releases/latest` with the header `User-Agent: deployer/<version>`. Nothing about your project, your targets or your files is sent. Like any HTTPS request, GitHub also sees your IP address.
- **How often:** a successful answer is cached for 24 hours, so the request is made at most once a day. The cache file is `<user cache folder>/deployer/update.json` (Windows `%LocalAppData%\deployer\`, macOS `~/Library/Caches/deployer/`, Linux `$XDG_CACHE_HOME/deployer/` or `~/.cache/deployer/`).
- **It never gets in the way:** it runs alongside the command, is capped at 2 seconds, and any failure is ignored silently. It never changes the exit code, and the notice is only shown when the command succeeded.
- **When it is skipped:** `DEPLOYER_NO_UPDATE_CHECK=1` is set, the variable `CI` is set (any value), or the binary is not a release build (version `dev`, as with `go install`).
- **Turn it off:** `export DEPLOYER_NO_UPDATE_CHECK=1` (PowerShell: `$env:DEPLOYER_NO_UPDATE_CHECK = "1"`; put it in your profile to make it permanent).

`deployer version --check` is the explicit version of this: it asks GitHub right now, ignoring the cache and those skip rules, and prints `atualizado` ("up to date") or the notice.

## Documentation

- [docs/schema.md](docs/schema.md): every `deployer.json` field, defaults and the exclude rules
- [docs/json-output.md](docs/json-output.md): the `--json` report, field by field, and exit codes
- [docs/examples](docs/examples): Laravel, Node and static-site configs
- [docs/design.md](docs/design.md): design notes (in Portuguese)
- [CHANGELOG.md](CHANGELOG.md)

## License

GNU General Public License v3.0 only. See [LICENSE](LICENSE).

SPDX-License-Identifier: GPL-3.0-only
