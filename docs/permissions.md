# Permissions

`deployer` sets the file and folder modes on the server from the `permissions` block. It never copies the modes of your local files, because Windows does not have them.

Without a `permissions` block, files get `0644` and folders `0755`.

## Laravel

```json
"permissions": { "preset": "laravel" }
```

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

Rules apply in this order: `defaults`, the preset, then `rules` from top to bottom. A block in the root of the file comes before the one in a target.

## Check the result

```console
$ deployer explain bin/start.sh --target prod
```

It prints each rule that matched and the final mode (`modo final`).

## Good to know

- Changing a rule is enough: the next plan shows a **chmod** line even if no file changed.
- A mode changed by hand on the server is put back by the next push. FTP cannot read modes: there, a mode is applied again only when you change the rule.
- Excluded files are never touched.
- `deployer` never runs `chown`. But a file it replaces is a new file, so it belongs to the login user.
- Some FTP servers refuse permission changes. The upload continues and a warning says so.
- Modes are not applied to a local folder on Windows.

All the details are in the [config reference](schema.md#permissions).
