# Several projects in one config

A `deployer.json` lists one or more *projects*. With more than one, such as a site and its API, even from separate repositories, one command sends them all, with one plan and one question.

`projects` needs v0.3.0, now [in beta](install.md#beta-versions). A config without it is the [simple format](schema.md#simple-format), which keeps working.

- [The config](#the-config)
- [Plan and push](#plan-and-push)
- [Bring files back and explain a path](#bring-files-back-and-explain-a-path)
- [What happens in a push](#what-happens-in-a-push)
- [Send a file with another name](#send-a-file-with-another-name)
- [Create folders on the server](#create-folders-on-the-server)
- [Create links on the server](#create-links-on-the-server)
- [Two projects on the same server](#two-projects-on-the-same-server)
- [Repeat less with `extends`](#repeat-less-with-extends)
- [Moving from the simple format](#moving-from-the-simple-format)

## The config

```json
{
  "exclude": [".env", ".env.*", "node_modules/"],
  "projects": {
    "api": {
      "path": "../my-api",
      "to": "api",
      "targets": ["vps"],
      "send_as": { ".env.production": ".env" },
      "hooks": { "remote": { "after": ["npm ci --omit=dev", "sudo -n systemctl restart api"] } }
    },
    "site": {
      "path": "../my-site",
      "source": "dist",
      "to": "site",
      "targets": ["vps"],
      "hooks": { "local": { "before": ["npm run build"] } }
    }
  },
  "targets": {
    "vps": { "type": "sftp", "host": "example.com", "user": "deploy", "path": "/var/www" }
  }
}
```

- A *project* says what to send: its folder, its rules and its commands. A *target* says only where: the server, the login and the base folder.
- `path` is the folder of the project, from the folder of `deployer.json`. Local commands run there.
- `source` is the folder to send, inside `path`. Here, the build runs in `../my-site` and only `dist` is sent.
- `to` is a folder inside the `path` of the target. The API above goes to `/var/www/api`.
- `exclude` and `permissions` at the top apply to every project, before its own.

Every field is in the [config reference](schema.md#projects).

## Plan and push

| Command | Projects |
|---|---|
| `deployer plan` | All |
| `deployer push` | All |
| `deployer push site api` | Only these two |
| `deployer push --target vps` | Only the ones that use this target, and only to it |

They always go in the order of the file, whatever the order in the command. If one depends on another, write it after.

The options of `push`, such as `--mirror`, apply to every project in the command. To use one on a single project, name it: `deployer push site --mirror`.

## Bring files back and explain a path

[`pull`](pull.md) is written in a project, and you name one project at a time: `deployer pull site`, or `deployer pull site logs/app.log`. If the project has several targets, add `--target`.

Everything on your computer starts from the project's `path`: `to`, local commands, `.gitignore`. On the server, the source starts from the target's `path` plus the project's `to`. What comes back must not be sent again by **any** project, because the folder of one may be inside the `source` of another; the message says which project needs the `exclude` line.

`deployer explain <path> --project site` shows the rules of a project: whether a path is sent, under which name, its mode, its owner and whether it is a link. The path starts from the project's `source`. With a single project, `--project` is not needed. `--target` must be one of its targets; without it, the first one is used.

## What happens in a push

1. The whole config is checked.
2. The `hooks.local.before` commands of every project run. A project with several targets builds only once.
3. `deployer` connects, locks every target and shows every plan.
4. It asks one question for all of them.
5. Each project is sent, with its remote commands before and after.
6. The `hooks.local.after` commands of a project run after its last target.

If something fails before step 5, such as a build, **nothing is sent**.

If a project fails during step 5 or 6, the push stops there, with exit code 1, and says where it stopped:

```
concluído: api → vps
falhou: site → vps
não começou: docs → vps
```

"Done, failed, not started." What was already sent stays online. Fix the problem and push again: it continues from there.

Projects with the same server and login share one connection.

Every build runs before any file is read. So two projects that send the same folder, with different `hooks.local.before`, cannot go in the same command: both would get the last build. `deployer` refuses, and you push one at a time. For the same reason, a `hooks.local.after` should not clean a folder that another project sends.

## Send a file with another name

`send_as` sends a file under another name, usually the production `.env`:

```json
"send_as": { ".env.production": ".env" }
```

The left side is the file on your computer, starting from the project's `path`. The right side is the name on the server. In the [simple format](schema.md#simple-format) it is called `files`, with the two sides the other way round.

- `send_as` always sends the file, even if it is in `exclude`.
- It is not sent under its own name too, not even by another project that has the same file.
- It can be outside the project, such as `../secrets/site.env`.
- It is never deleted from the server, and arrives with mode `600`. The web server must not publish it.

It is sent again whenever it changes. To send it only once and then leave the server's copy alone, use `keep`:

```json
"send_as": { ".env.example": { "to": ".env", "if_exists": "keep" } }
```

If the name of the file on your computer uses a variable, as in `secrets/${STAGE}.env`, define it even when you push another project that sends the same folder. Without it, `deployer` cannot tell which file is the secret one, and refuses the push. If the path starts with the variable, it is taken as a path inside the project. The same goes for `key_file`, `password_file` and `passphrase_file` of every target in the file, including those this push does not use; these start from the folder of `deployer.json`. Each project reads a target with its own `env_file` over the one at the top; a target that no project uses has only the one at the top.

## Create folders on the server

`folders` creates folders that your project does not have, or that are in `exclude`, and sets their permission:

```json
"folders": {
  "storage/app": "2775",
  "uploads": { "mode": "0775", "if_exists": "keep" }
}
```

- The left side is the folder on the server. The value is a mode, written as in [`permissions`](permissions.md), and wins over the rules there.
- A folder that already exists gets the mode. With `keep`, it stays as it is.
- The folder is never deleted, not with `--mirror` and not after it leaves the config.
- What is inside follows the normal rules, so `--mirror` deletes files there that `deployer` did not send. To keep them, add the folder to `exclude`; it is still created.
- Modes need a server that accepts them. A Windows folder has none.

## Create links on the server

`symlinks` creates symbolic links on the server. The common case is shared hosting, where the site must be served from `public_html` and your project has `public`:

```json
"symlinks": { "public_html": { "to": "public", "if_exists": "backup" } }
```

The left side is the link. `to` is where it points, starting from the folder of the link, as in `ln -s`. Without `if_exists`, you can write just `"public_html": "public"`.

A link that already points there is left alone, and one that points somewhere else is changed. If a **real file or folder** is in the place of the link, `if_exists` decides:

| `if_exists` | What happens to what is there |
|---|---|
| not written | The push stops before sending anything |
| `backup` | It is renamed to `public_html.old`, or `.old-2`, `.old-3` if that name is taken |
| `replace` | It is **deleted**, with everything inside. The plan shows how many items |
| `keep` | It stays, and the link is not created |

- Links are created after all the files are sent. If a file fails, no link changes.
- If the server refuses the link, or the link leads to something that does not exist, what was there goes back to its place and the push fails. Where there was nothing, a link to something that does not exist yet is created, with a warning.
- If the same push deletes the place the link points to, which only `--mirror` does, the link waits for the next push, with a warning.
- If your project has no files at all, `replace` stops the push, as with any other deletion. Use `--allow-empty` if that is what you want.
- Nothing is sent to the path of the link, even if your project has a folder with that name.
- `--mirror` does not delete the link, nor the `.old` copies while `if_exists` is `backup`.
- After you remove a link from the config, it stays on the server, but `--mirror` deletes it.
- FTP cannot create links: `deployer validate` refuses. On a `local` target on Windows, your user must be allowed to create them.
- Because it changes what your site serves, `deployer` [asks if you trust](trust.md) a config with `symlinks`.

## Two projects on the same server

Each project deletes and replaces only inside its own destination, so two of them cannot share one. `deployer validate`, `plan` and `push` refuse:

- two projects with the same destination;
- a project inside the destination of another one, unless the outer one excludes that folder;
- a `send_as` or `folders` that writes inside the destination of another project;
- a `symlinks` that would replace the destination of another project, or a folder above it;
- a `local` target over the folder that another project sends.

For a site in `/var/www` with an API in `/var/www/api`, add `"/api/"` to the `exclude` of the site. The message gives the exact line.

`push --mirror` also refuses, before connecting, when another project, or another target of the same project, has no value for the `host`, `user`, `port` or `path` of its target (a variable that is not set) and could be on the same destination: the message names the project, the target and the variable. The same goes when the missing value could put its `state_dir` inside your destination. Define the variable, or push without `--mirror`.

The check compares the servers, users and folders as they are written. If one server has two names, two users reach the same folder, or a folder on the server is a link to another one, `deployer` cannot tell that they are the same.

## Repeat less with `extends`

A project can start from another one and change only what is different:

```json
"site-test": { "extends": "site", "to": "site-test", "send_as": { ".env.test": ".env" } }
```

A field written here replaces the whole inherited one. Only `exclude` is added to it.

Each project can also have its own `env_file`, whose values win over the one at the top of the file. So the same target can point to a different server for each project, with [`${VAR}`](hooks.md#variables).

## Moving from the simple format

1. Move `source`, `exclude`, `permissions`, `files`, `hooks` and `pull` from the target, or from the top, into a project. In the target, leave only the connection. To keep commands such as `deployer push prod`, give the project the name of the target.
2. Turn each `files` entry around and call it `send_as`.
3. Paths in the project start from its `path`, not from the folder of `deployer.json`.

If the server, the user and the final folder stay the same, the [history](deploying.md#where-the-history-is-kept) is still found, and nothing is sent again.
