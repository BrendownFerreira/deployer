# Contributing

## Report a problem

Open an [issue](https://github.com/BrendownFerreira/deployer/issues) with the command you ran, what it printed, the output of `deployer version`, and your system. Remove server addresses, user names and paths you do not want to make public.

For a security problem, follow [SECURITY.md](SECURITY.md) instead.

## Build and test

You need Go, in the version written in [go.mod](go.mod).

```sh
go build ./cmd/deployer     # the binary lands in the current folder
go test ./...
go vet ./...
```

The tests start their own SFTP and FTP servers on this machine, so no setup or real server is needed. CI runs them on Windows and Linux.

## Where things are

| Folder | What it holds |
|---|---|
| `cmd/deployer` | The entry point |
| `internal/cli` | Commands, help and output |
| `internal/config`, `schema` | Reading and checking `deployer.json` |
| `internal/scan`, `internal/match`, `internal/perm` | Source files, `exclude` patterns, permissions |
| `internal/plan`, `internal/apply` | Working out the changes, and making them |
| `internal/hooks` | Running the commands of `hooks` |
| `internal/pull` | Bringing files back |
| `internal/transport` | SFTP, FTP and local folders, behind one interface |
| `internal/state`, `internal/trust` | Deploy history and lock; trusted configs |
| The other `internal` folders | Small helpers: opening connections, the list of sent files, system paths, the update check |
| `skill` | The agent guide shipped in the binary |

The reasons behind each part are in the [design notes](docs/design/README.md), in Portuguese. Comments such as `design §7.4` point to sections of them.

## Pull requests

- For anything larger than a fix, open an issue first.
- Add a test that fails without your change.
- Update the docs and the *Unreleased* part of [CHANGELOG.md](CHANGELOG.md) when users will notice the change.
- Update [skill/SKILL.md](skill/SKILL.md) as well when a command, option, field or rule changes. It is the guide agents follow, and it ships in the binary.
- Program messages and code comments are in Portuguese; the docs are in English.
- Commits and pull requests carry no AI co-author or tool footer.
