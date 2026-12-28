# Targets and login

A target is a place you deploy to: only the server, the login and the base folder. Give each one a name and write it in the `targets` of a [project](projects.md). `deployer push --target prod` sends only what goes there.

- [SFTP](#sftp): most servers and VPS
- [FTP](#ftp): shared hosting
- [Local folder](#local-folder): a folder, a NAS or a network share

## Passwords and passphrases

Pick one way for the password, and one for the passphrase of an SSH key. Two of the same row is an error.

| | Text | In a file | In a variable |
|---|---|---|---|
| Password | `password` | `password_file` | `password_env` |
| Passphrase | `passphrase` | `passphrase_file` | `passphrase_env` |

- **Text:** `"password": "my-password"`. Whoever can read `deployer.json` can read it, also in the history of your repository. `"password": "${PROD_PASSWORD}"` takes it from a [variable](hooks.md#variables) instead. In the text, write `$$` for a `$` that comes before another `$` or a `{`.
- **In a file:** `"password_file": "~/.secrets/prod.txt"`. The file has only the password. A relative path starts from the folder of `deployer.json`. It must be plain UTF-8 text; the line break at the end is ignored.
- **In a variable:** `"password_env": "PROD_PASSWORD"` has only the **name** of the variable, which you set in your terminal:

```sh
read -rsp 'Password: ' PROD_PASSWORD && export PROD_PASSWORD     # Linux (bash)
```

```powershell
$env:PROD_PASSWORD = [Net.NetworkCredential]::new('', (Read-Host 'Password' -AsSecureString)).Password     # Windows PowerShell
```

Both ask for the password, so that it does not stay in the history of your terminal. The variable lasts until you close that terminal. Set it again in a new one, or keep it in an [`env_file`](hooks.md#variables).

The output shows `***` in place of a password or passphrase. A password, passphrase or key file inside your project is never sent to a server.

If the path of one of these files uses a variable, define it, also when you push to another target. Without it, `deployer` cannot tell which file is the secret one: when the file may be inside what you send, the push is refused. In a config without `projects`, `key` only warns, as configs that already worked must keep working.

## SFTP

```json
"prod": {
  "type": "sftp",
  "host": "example.com",
  "user": "deploy",
  "path": "/var/www/my-site"
}
```

If `ssh deploy@example.com` already works with an SSH agent or a default key without a passphrase, there is nothing else to set. The first push creates `path` if it does not exist, so the login user must be allowed to write there. `deployer` does not read `~/.ssh/config`, so host aliases do not work.

| To log in with | Add |
|---|---|
| A specific key | `"key_file": "~/.ssh/deploy_key"` |
| A key with a passphrase | `"key_file": "..."` and [a passphrase](#passwords-and-passphrases) |
| A password | [One of the three ways](#passwords-and-passphrases) |
| Another port | `"port": 2222` |

Keys must be in the OpenSSH or PEM format (`.pem`). A PuTTY key (`.ppk`) does not work: open it in PuTTYgen and use *Conversions > Export OpenSSH key*.

It tries, in this order: `key_file`, the key file in the `DEPLOYER_SSH_KEY` variable, the SSH agent, the default keys in `~/.ssh` (`id_ed25519`, `id_ecdsa`, `id_rsa`), and the password. The agent is the one in `SSH_AUTH_SOCK` on Linux, and the OpenSSH agent on Windows (not Pageant). A key with a passphrase that you did not give works only through the agent. If the file named by `key_file` or `DEPLOYER_SSH_KEY` does not exist, that is an error: the next option is not tried.

### The first connection to a server

`deployer` refuses a server it has never seen, and shows its fingerprint:

```
host example.com:22 não está no known_hosts (chave SHA256:...); confira a impressão digital e use --accept-new-host para confiar nele
```

"This host is not in `known_hosts`. Check the fingerprint, and use `--accept-new-host` to trust it." Compare it with the one your hosting provider shows. On your own server, open its console in the provider's panel and run:

```sh
for f in /etc/ssh/ssh_host_*_key.pub; do ssh-keygen -lf "$f"; done
```

It shows one line for each key of the server. The fingerprint is right when it is the same as **one** of them. Then run once:

```sh
deployer push --target prod --dry-run --accept-new-host
```

Without `--target`, it accepts the new key of every server in the file.

That saves the server's key and shows the plan, without deploying. If the key of a known server **changes**, it is always an error, because someone may be intercepting the connection. If you know why it changed, see `key mismatch` in [Troubleshooting](troubleshooting.md#connection).

## FTP

```json
"prod": {
  "type": "ftp",
  "host": "ftp.example.com",
  "user": "u123",
  "password_env": "PROD_PASSWORD",
  "path": "/public_html"
}
```

Your hosting panel shows the host, the user and the folder, usually under "FTP accounts". If the login already lands inside the site folder, `path` is `/`. Before you run `plan`, set the `PROD_PASSWORD` variable with the [command above](#passwords-and-passphrases), or give the password in another way. With a variable or a file, `deployer` asks for your [trust](trust.md) the first time.

The connection is encrypted by default. If your provider needs something else, set `tls`:

| `tls` | Meaning | Port |
|---|---|---|
| `explicit` | Encrypted (FTPES). The default | 21 |
| `implicit` | Encrypted from the start (FTPS) | 990 |
| `none` | **Not encrypted:** the password and files can be read on the network. Every run warns you | 21 |

FTP does less than SFTP: it cannot run commands on the server, and some servers do not give file dates or accept permission changes. If you deploy from more than one computer, read [where the history is kept](deploying.md#where-the-history-is-kept).

## Local folder

```json
"nas": {
  "type": "local",
  "path": "//nas/sites/my-site"
}
```

`path` can be a folder on this computer or on the network. It cannot be the folder you send (the project's `source`), or be inside it, or contain it.

A local target asks for your [trust](trust.md) the first time.

## Paths

Write `path` and `state_dir` as full paths, starting with `/`, on SFTP and FTP. A relative one starts from the folder where the login lands, and `--mirror` may refuse to run because it cannot be sure where the state is.

On a local target, a relative path starts from the folder of `deployer.json`.
