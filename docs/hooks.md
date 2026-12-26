# Hooks, extra files and variables

Three optional blocks for a target, for when copying files is not enough:

```json
"prod": {
  "type": "sftp",
  "host": "${DEPLOY_HOST}",
  "user": "deploy",
  "path": "/var/www/my-site",
  "files": { ".env": "../secrets/my-site.env" },
  "hooks": {
    "local":  { "before": ["npm run build"] },
    "remote": { "after": ["npm ci --omit=dev", "sudo -n systemctl restart my-site"] }
  }
}
```

A config with any of them asks for your [trust](trust.md) first.

## Hooks: run commands

| Hook | When it runs | Where |
|---|---|---|
| `local.before` | First of all, before the plan is made. Good for a build | Your computer |
| `remote.before` | After you confirm, before the upload | The server |
| `remote.after` | After the upload, if nothing failed | The server |
| `local.after` | Last, if nothing failed | Your computer |

- Commands run one at a time. The first one that fails stops the rest, and the exit code is 1.
- `remote` works only on SFTP. The commands run inside the target's `path`, as the login user.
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

`files` sends a file that is not part of the project, usually one with secrets:

```json
"files": { ".env": "../secrets/my-site.env" }
```

The name on the left is the place on the server, inside `path`. The one on the right is the file on your computer, starting from the folder of `deployer.json`.

- It gets mode `600` (only its owner can read it) where the server allows it. Some FTP servers refuse, and a warning names the file.
- **If your app runs as another user**, such as `www-data`, it cannot read a `600` file, and it may stop working. Open the file to the group, in the target, and [put that user in the group](permissions.md#if-your-app-runs-as-another-user):

  ```json
  "permissions": { "rules": { ".env": "0640" } }
  ```

- **Do not send it to a folder the web server publishes**, or anyone could download it. In Laravel, the web server should publish only `public/`. If your `path` is the public folder, see [below](#on-shared-hosting).
- It is never deleted, not even with `--mirror` or after you remove it from the config.
- If the server already has that file, it is replaced, and the plan warns you.
- Its content is never printed. Its local path is shown only when you are asked to [trust](trust.md) the config.

Keep `.env` in `exclude` too, if there is one in the project: the same file cannot come from two places.

### On shared hosting

If your `path` is the public folder, such as `/public_html`, send the `.env` with a second target, to a folder outside it, and make your app read it from there:

```json
"secrets": {
  "type": "ftp",
  "host": "ftp.example.com",
  "user": "u123",
  "password_env": "PROD_PASSWORD",
  "path": "/private",
  "exclude": ["**"],
  "files": { ".env": "../secrets/my-site.env" }
}
```

`"exclude": ["**"]` leaves out the whole project, so `deployer push secrets` sends only the `.env`. For Laravel, send the project to a folder such as `/my-app` and point the domain at `/my-app/public` instead. If your login sees only the public folder, create the file in your provider's panel.

## Variables

`${NAME}` is replaced by the environment variable, so the config can go to git without the server's address:

```json
"host": "${DEPLOY_HOST}",
"port": "${DEPLOY_PORT}"
```

- A variable that does not exist is an error, never an empty string.
- `deployer validate --target prod` checks that every `${NAME}` a push to `prod` uses is set. It does not check the password variable, nor whether the files in `files` exist.
- In a hook, `${NAME}` is the value on **your** computer. For a variable of the server, write `$NAME`.
- Values used in hooks are shown as `***` in the output.
- **Do not put a password in a hook with `${NAME}`.** The value becomes part of the command: other users of that machine may see it in the list of processes, and characters such as `&`, `$` or `;` in it are read by the shell. Let your script read the password from a file on the server, such as `~/.my.cnf` or the `.env`. Run `chmod 600 ~/.my.cnf` there, so that only the login user can read it.
- For a real `$`, write `$$`.

The [config reference](schema.md#hooks) has every rule, and there is a [complete example](examples/node-hooks.json).
