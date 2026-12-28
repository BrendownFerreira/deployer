# Hooks, extra files and variables

Optional fields of a [project](projects.md), for when copying files is not enough:

```json
"site": {
  "targets": ["prod"],
  "send_as": { "../secrets/my-site.env": ".env" },
  "hooks": {
    "local":  { "before": ["npm run build"] },
    "remote": { "after": ["npm ci --omit=dev", "sudo -n systemctl restart my-site"] }
  }
}
```

In the [simple format](schema.md#simple-format), they go inside the target, and `send_as` is called `files`. A config with any of them asks for your [trust](trust.md) first.

## Hooks: run commands

| Hook | When it runs | Where |
|---|---|---|
| `local.before` | First of all, before the plan is made. Good for a build | Your computer, in the project's `path` |
| `remote.before` | After you confirm, before the upload | The server |
| `remote.after` | After the upload, if nothing failed | The server |
| `local.after` | Last, if nothing failed | Your computer |

- Commands run one at a time. The first one that fails stops the rest, and the exit code is 1.
- `remote` works only on SFTP. The commands run inside the destination folder, the target's `path` plus the project's `to`, as the login user.
- They do not run in an interactive terminal, so a program installed with `nvm`, for example, may give `command not found`. Use its full path, which `which npm` shows on the server.
- Nobody can type a password there. If a command needs root, allow only that command without a password, and call it with `sudo -n`. On the server, run `sudo visudo -f /etc/sudoers.d/my-site` and write:

  ```
  deploy ALL=(root) NOPASSWD: /usr/bin/systemctl restart my-site
  ```

- `plan` lists the commands and runs none of them. Because of that, a plan does not include what your build would change. If `source` is a build folder that does not exist yet, `plan` fails: run your build once first.
- `push --no-hooks` deploys without running any.
- If no file changed, the `remote` commands and `local.after` still run. A push can be just a restart.

If `remote.after` fails, the files are already on the server. Fix the cause and push again.

## Extra files: send the `.env`

[`send_as`](projects.md#send-a-file-with-another-name) sends a file under another name. It can be a file that is not part of the project, usually one with secrets:

```json
"send_as": { "../secrets/my-site.env": ".env" }
```

The name on the left is the file on your computer, starting from the project's `path`. The one on the right is the place on the server.

- It gets mode `600` (only its owner can read it) where the server allows it. Some FTP servers refuse, and a warning names the file.
- **If your app runs as another user**, such as `www-data`, it cannot read a `600` file, and it may stop working. Open the file to the group, in the project, and [put that user in the group](permissions.md#if-your-app-runs-as-another-user):

  ```json
  "permissions": { "rules": { ".env": "0640" } }
  ```

- **Do not send it to a folder the web server publishes**, or anyone could download it. In Laravel, the web server should publish only `public/`. If your `path` is the public folder, see [below](#on-shared-hosting).
- It is never deleted, not even with `--mirror` or after you remove it from the config.
- If the server already has that file, it is replaced, and the plan warns you.
- Its content is never printed. Its local path is shown only when you are asked to [trust](trust.md) the config.

Keep `.env` in `exclude` too, if there is one in the project: the same destination cannot come from two places.

### On shared hosting

If your `path` is the public folder, such as `/public_html`, send the `.env` with a second project, to a folder outside it, and make your app read it from there:

```json
{
  "exclude": [".env", ".env.*"],
  "projects": {
    "site": { "targets": ["public"] },
    "secrets": {
      "targets": ["private"],
      "exclude": ["**"],
      "send_as": { "../secrets/my-site.env": ".env" }
    }
  },
  "targets": {
    "public":  { "type": "ftp", "host": "ftp.example.com", "user": "u123", "password_env": "PROD_PASSWORD", "path": "/public_html" },
    "private": { "type": "ftp", "host": "ftp.example.com", "user": "u123", "password_env": "PROD_PASSWORD", "path": "/private" }
  }
}
```

`"exclude": ["**"]` leaves out the whole folder, so `deployer push secrets` sends only the `.env`. For Laravel, send the project to a folder such as `/my-app` and point the domain at `/my-app/public` instead. If your login sees only the public folder, create the file in your provider's panel.

### Laravel on shared hosting with SSH

If your plan has SSH, start from [this example](examples/laravel-shared-hosting.json). `path` is the folder that **contains** `public_html`, and the site is served through a link:

- **`public_html` becomes a link to `public`** ([`symlinks`](projects.md#create-links-on-the-server)), so visitors reach only the public folder. The first time, a `public_html` that already exists is renamed to `public_html.old`, not deleted. Check that your provider follows links.
- **`public/storage`** is a link to `../storage/app/public`, made the same way, instead of `php artisan storage:link`.
- **`vendor` is not sent.** Composer installs it on the server, from your `composer.lock`. There are far fewer files to send and to read, so each push is much faster.
- **`.env.production`**, on your computer, is sent as the `.env` of the server. The `DEPLOY_PROD_*` variables stay in your local `.env`.

Change these before the first push:

- `/opt/alt/php85/usr/bin/php` is the PHP 8.5 of many providers that use CloudLinux. The plain `php` of the terminal can be another version than the one of the site. `ls /opt/alt/*/usr/bin/php` shows the ones your server has.
- `artisan migrate --force` changes the database without asking. Make a backup first, or remove the line.

Between the upload and the end of the commands, the site already runs the new code. If one fails, fix the cause and push again: all of them can run more than once.

## Variables

`${NAME}` is replaced by the environment variable, so the config can go to git without the server's address:

```json
"host": "${DEPLOY_HOST}",
"port": "${DEPLOY_PORT}"
```

Set the variables in your terminal, or keep them in a file and name it in `env_file`, at the top of `deployer.json`:

```json
{
  "env_file": ".env",
  "exclude": [".env", ".env.*"],
  "projects": { "site": { "targets": ["prod"] } },
  "targets": {
    "prod": {
      "type": "sftp",
      "host": "${DEPLOY_HOST}",
      "port": "${DEPLOY_PORT}",
      "user": "deploy",
      "path": "/var/www/my-site"
    }
  }
}
```

The file `.env`, next to `deployer.json`, has one `NAME=value` per line:

```
DEPLOY_HOST=example.com
DEPLOY_PORT=22
```

- **Add it to `.gitignore`.** It is never sent to the server.
- It can be the `.env` that your app already uses: only the names written in `deployer.json` are read from it. If you change that file often, use one just for the deploy, such as `.env.deploy`, so that you are not asked for trust each time.
- With [`send_as`](#extra-files-send-the-env), if you send that same `.env` to the server, the deploy variables go with it.
- It can also have the variables of `password_env` and `passphrase_env`. The password is then saved on your disk, readable by whoever can open the file.
- A variable set in the terminal wins over the file. In CI, where the file does not exist, set the variables there.
- When the file changes, `deployer` asks for your [trust](trust.md) again, because it can choose the server and the commands.
- If a value has ` #` in it, put it in quotes: `NAME="a #b"`.

About `${NAME}`:

- A variable that does not exist is an error, never an empty string.
- `deployer validate --target prod` checks that every `${NAME}` a push to `prod` uses is set. It does not check the variable of `password_env`, nor whether a password file exists, nor whether the files in `send_as` exist.
- In a hook, `${NAME}` is the value on **your** computer. For a variable of the server, write `$NAME`.
- Values used in hooks are shown as `***` in the output.
- **Do not put a password in a hook with `${NAME}`.** The value becomes part of the command: other users of that machine may see it in the list of processes, and characters such as `&`, `$` or `;` in it are read by the shell. Let your script read the password from a file on the server, such as `~/.my.cnf` or the `.env`. Run `chmod 600 ~/.my.cnf` there, so that only the login user can read it.
- For a real `$`, write `$$`.

The [config reference](schema.md#hooks) has every rule, and there is a [complete example](examples/node-hooks.json).
