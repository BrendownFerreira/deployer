# deployer

[![CI](https://github.com/BrendownFerreira/deployer/actions/workflows/ci.yml/badge.svg)](https://github.com/BrendownFerreira/deployer/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/BrendownFerreira/deployer)](https://github.com/BrendownFerreira/deployer/releases/latest)
[![License: GPL-3.0](https://img.shields.io/badge/license-GPL--3.0-blue)](LICENSE)

Deploy a project folder over SFTP, FTP or to a local or network folder. `deployer` sends only what changed, and always shows you the plan first.

```console
$ deployer plan prod        # what would change? nothing is touched
$ deployer push prod        # shows the same plan, asks, then applies it
```

- **No surprises.** You see every upload and every delete before it happens.
- **It deletes only what it sent**, unless you ask for [`--mirror`](docs/deploying.md#what-gets-deleted). The `.env`, logs and user uploads on the server stay where they are. A file there with the same name as one of yours is replaced, and the plan lists it first.
- **Nothing to install on the server.** One binary on your machine, for Windows or Linux, and one `deployer.json` in your project.
- **Log in your way.** SSH keys, or a password from a variable, a file or the config itself.
- **Works both ways.** `deployer pull` brings backups and logs back from the server. New in v0.3.0, now [in beta](docs/install.md#beta-versions).

> The program's messages are in Portuguese. These docs are in English and translate the messages you will meet.

## Install

**With Go** (1.27.5 or newer):

```sh
go install github.com/BrendownFerreira/deployer/cmd/deployer@latest
```

**Without Go:** download the file for your system from the [latest release](https://github.com/BrendownFerreira/deployer/releases/latest), extract it, and put the `deployer` program in a folder of your `PATH`. The [install guide](docs/install.md) has the exact commands for Windows and Linux.

Check that it works:

```sh
deployer version
```

## Quick start

**1. Create `deployer.json`** in your project folder. Change the host, user and path to yours:

```json
{
  "exclude": [".env", ".env.*", "node_modules/"],
  "targets": {
    "prod": {
      "type": "sftp",
      "host": "example.com",
      "user": "deploy",
      "path": "/var/www/my-site"
    }
  }
}
```

Everything in the project folder is sent, except `.git/`, `deployer.json` and what you list in `exclude`, so list your dumps and private files too. To send only a build folder, add `"source": "dist"` at the top, and run your build before `plan`.

A *target* is a place you deploy to; `prod` is just the name you give it. This one logs in with your SSH agent, or with a default key in `~/.ssh` that has no passphrase. The first push creates `path` on the server, if the login user may write there.

- **Shared hosting with FTP?** Replace the whole `prod` block with [this one](docs/targets.md#ftp), and set the password as that page shows.
- **Another key, a passphrase, or a password over SFTP?** See [the SFTP options](docs/targets.md#sftp).

**2. Check the file:**

```console
$ deployer validate
deployer.json é válido (1 alvo(s): prod)
```

"The file is valid, with 1 target: prod."

**3. See the plan.** Nothing is changed on the server:

```console
$ deployer plan prod
Plano para prod (primeiro deploy): enviar 2, apagar 0, ...
Pastas novas (1):
  + css
Enviar (2):
  + css/app.css
  + index.html
```

"Plan for prod (first deploy): upload 2, delete 0. New folders: css. Upload: css/app.css, index.html."

**Is the site already online?** Look for `Não rastreados que serão sobrescritos`: these files on the server will be **replaced** by yours. The ones in `Estrangeiros` are left alone; ignore the `--mirror` in that title, which would delete them. Make a backup first: a push cannot be undone. [Every section explained](docs/deploying.md#reading-a-plan).

**Stopped with `não está no known_hosts`?** OpenSSH on this computer does not know that server yet, even if you already use it in PuTTY or FileZilla. [Check the fingerprint](docs/targets.md#the-first-connection-to-a-server) in the message, then run this once. It saves the server's key and shows the plan, without deploying:

```sh
deployer push prod --dry-run --accept-new-host
```

**Asked `Confiar neste deployer.json?`** ("Trust this file?") The file can run commands, bring files back, or use a password or files outside the project. Read it, and answer `y` if you agree with it. [Why it asks](docs/trust.md).

**Another message?** Look it up in [Troubleshooting](docs/troubleshooting.md). On FTP, `estado guardado só nesta máquina` is normal: always push from the same computer, or [share the history](docs/deploying.md#where-the-history-is-kept).

**4. Deploy.** `push` shows the plan again and asks; answer `y` to apply:

```console
$ deployer push prod
...
Aplicar? [s/N] y
Concluído: 2 enviados, 0 apagados, 0 chmod, 0 falhas
```

"Apply? Done: 2 uploaded, 0 deleted, 0 permission changes, 0 failures."

That is the whole workflow: edit, `plan`, `push`. The next push sends only the files you changed.

## Commands

| Command | What it does |
|---|---|
| `deployer init` | Creates an example `deployer.json` to edit |
| `deployer validate` | Checks the config |
| `deployer plan <target>` | Shows what would change, and changes nothing |
| `deployer push <target>` | Deploys, after asking. `-y` skips the question |
| `deployer pull <target>` | Brings files back from the server |
| `deployer explain <path>` | Tells whether a file is excluded, and which permission it gets |
| `deployer trust` | Marks the current `deployer.json` as reviewed |
| `deployer help <command>` | Shows every option of a command |

Commands read the `deployer.json` of the current folder. Use `-c <file>` for another one.

## Common needs

**Run commands on deploy, and send the production `.env`.** Build before the upload, restart after it:

```json
"files": { ".env": "../secrets/my-site.env" },
"hooks": {
  "local":  { "before": ["npm run build"] },
  "remote": { "after": ["npm ci --omit=dev", "sudo -n systemctl restart my-site"] }
}
```

These go inside a target, after `path`; put a comma between the fields. In `files`, the left side is the name on the server, and the right side is the file on your computer. `remote` commands need SFTP: on FTP, leave that line out. The `npm` commands are for a Node site; use your own. Before the first push, read [Hooks, extra files and variables](docs/hooks.md): the web server must not publish the `.env`, your app must be able to read it, and `sudo -n` needs a rule on the server.

**Bring the latest database backup home:**

```json
"pull": { "database": { "path": "backups/database", "latest": 1 } }
```

This also goes inside a target. It copies the newest file of `backups/database`, a folder inside the target's `path` on the server, to the same folder in your project. Add `"/backups/"` to the `exclude` at the top of the file, so that the next push does not send the backup back, and run `deployer pull prod`.

Backups must not be where the web server publishes them. If yours are outside the site folder, see [this example](docs/pull.md#backups-outside-the-site-folder).

**Set file permissions**, for Laravel for example: `"permissions": { "preset": "laravel" }`. See [Permissions](docs/permissions.md).

**Start from a ready config:**

- [Laravel](docs/examples/laravel.json). The web server must publish only the project's `public/` folder, never the whole `path`.
- [Laravel on shared hosting with SSH](docs/examples/laravel-shared-hosting.json): Composer runs on the server ([how it works](docs/hooks.md#laravel-on-shared-hosting-with-ssh)).
- [Node](docs/examples/node.json), and [Node with hooks](docs/examples/node-hooks.json).
- [Static site over FTP](docs/examples/static.json). Remove `state_dir` if your login sees only the site folder ([why](docs/deploying.md#where-the-history-is-kept)).

## Documentation

| I want to... | Read |
|---|---|
| Install, update or try a beta | [Install](docs/install.md) |
| Understand plans, deletes and state | [How deploys work](docs/deploying.md) |
| Connect with a key, password or FTP | [Targets and login](docs/targets.md) |
| Run commands, or send the `.env` | [Hooks, extra files and variables](docs/hooks.md) |
| Deploy several projects at once | [Several projects](docs/projects.md) |
| Bring back backups, logs or uploads | [Bringing files back](docs/pull.md) |
| Look up a field of `deployer.json` | [Config reference](docs/schema.md) |
| Use it in scripts or CI | [Automation](docs/automation.md) |
| Use it with a coding agent | [Coding agents](docs/coding-agents.md) |
| Fix a problem | [Troubleshooting](docs/troubleshooting.md) |

The [full index](docs/README.md) lists everything, and the [changelog](CHANGELOG.md) says what changed in each version.

## Contributing

Bug reports and pull requests are welcome. [CONTRIBUTING.md](CONTRIBUTING.md) explains how to build and test. For a security problem, see [SECURITY.md](SECURITY.md).

## Author

Created and maintained by [Brendown Ferreira](https://github.com/BrendownFerreira).

## License

[GPL-3.0-only](LICENSE)
