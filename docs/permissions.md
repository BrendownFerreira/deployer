# Permissions

`deployer` sets the file and folder modes on the server from the `permissions` block. It never copies the modes of your local files, because Windows does not have them.

Without a `permissions` block, files get `0644` and folders `0755`.

## Laravel

```json
"permissions": { "preset": "laravel" }
```

It goes in a [project](projects.md), or at the top of `deployer.json` for all of them.

This makes `storage/` and `bootstrap/cache/` writable by the group, with everything in them, and `artisan` executable.

## If your app runs as another user

Files on the server belong to the login user and to its group. If the web server or PHP runs as another user, such as `www-data`, that user must be in the group to use what you open to the group. Do it once on the server, for the login user `deploy`:

```sh
sudo usermod -aG "$(id -gn deploy)" www-data
```

Then restart PHP or the web server. Do not use `777`: it lets every user of the server write there.

## Your own rules

```json
"permissions": {
  "defaults": { "file": "0644", "dir": "0755" },
  "rules": {
    "storage/**":      "g+w",
    "bin/start.sh":    "+x",
    "public/uploads/": { "dir": "2775", "file": "0664" }
  }
}
```

- `g+w`, `+x` or `o-r` changes the current mode, like the `chmod` command.
- `"0640"` replaces it.
- `{ "dir": ..., "file": ... }` gives folders and files different modes.

Rules apply in this order: `defaults`, the preset, then `rules` from top to bottom. A block at the top of the file comes before the one in a project.

## Owner and group

In a project, `owner` also sets who the files belong to (the [simple format](schema.md#simple-format) does not have it):

```json
{
  "exclude": [".env", ".env.*"],
  "projects": {
    "api": {
      "targets": ["vps"],
      "permissions": {
        "owner": {
          "uploads/": ":www-data",
          "bin/worker.sh": "app:app"
        }
      }
    }
  },
  "targets": {
    "vps": { "type": "sftp", "host": "example.com", "user": "deploy", "path": "/var/www" }
  }
}
```

- The value is `"user"`, `"user:group"` or `":group"`, with names or numbers. The patterns and their order are the same as in `rules`. User and group are decided apart: the last rule that sets each one wins, and what no rule sets stays as it is.
- It applies to what `deployer` sends, `send_as` and `folders` included, never to what is in `exclude`. A folder that already exists with `if_exists` as `keep`, and a `send_as` file kept the same way, are not touched.
- Names are turned into numbers with `id` and `getent` on the server before anything is sent, also the names of rules that match nothing today. An unknown name stops the push with exit code 2. If the server does not run commands, use numbers.
- The plan lists under **Dono** what will change. `2775` and `4755` stay: a file that is sent gets its owner and mode before it takes its name, and every mode change on what is already there runs before any owner change. A file that asks for setuid or setgid and has the wrong owner or mode is sent again. Folders and files are handed over from the deepest one up.
- Changing the user usually needs `root`, and changing the group needs the login user to be in it. A refusal is a failure of that item: the other files, links and deletions go on, but the push ends with failure (exit code 1), so the `after` hooks and the next projects do not run. The next push tries again, and until it works the file does not get its setuid or setgid bits.
- A `send_as` file with `if_exists` as `keep` whose change was refused is not tried again: the next push finds it on the server and does not touch it.
- With a `root` login and a folder that another account can write to, that account can swap a folder for a link during the push. On SFTP, the upload and the permission changes follow the link, and the uploaded file gets the owner you asked for. On a local folder, the permission changes and the upload of a file that gets an owner do not follow it. The owner change of what is already there does not follow it either, except on an SFTP server that does not run commands.
- It works on SFTP, and on a local folder on Linux. On FTP and on a local folder on Windows it is an error.

## Folders

To create a folder on the server with its permission, even one that is not in your project, use [`folders`](projects.md#create-folders-on-the-server), not a command.

## Check the result

```console
$ deployer explain bin/start.sh
```

With several projects, add `--project <name>`. In the [simple format](schema.md#simple-format), add `--target <name>`. It prints each rule that matched and the final mode (`modo final`).

## Good to know

- Changing a rule is enough: the next plan shows a **chmod** line even if no file changed.
- A mode changed by hand on the server is put back by the next push. FTP cannot read modes: there, a mode is applied again only when you change the rule.
- Excluded files are never touched.
- Without [`owner`](#owner-and-group), `deployer` never changes who a file belongs to. But a file it replaces is a new file, so it belongs to the login user.
- Some FTP servers refuse permission changes. The upload continues and a warning says so.
- Modes are not applied to a local folder on Windows.

All the details are in the [config reference](schema.md#permissions).
