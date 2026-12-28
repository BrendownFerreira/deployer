# deployer

Go CLI that deploys a project folder over SFTP, FTP or to a local folder, and brings files back with `pull`. Windows and Linux only.

## Before you change something, read

| Working on | Read |
|---|---|
| Build, tests, code layout | [CONTRIBUTING.md](CONTRIBUTING.md) |
| Fields of `deployer.json` | [docs/schema.md](docs/schema.md) and `schema/deployer.schema.json` |
| `--json` output, exit codes | [docs/json-output.md](docs/json-output.md) |
| Any behaviour users see | its guide, in the [docs index](docs/README.md) |
| Why it works this way | [docs/design/](docs/design/README.md) (in Portuguese) |
| How agents use the tool | [skill/SKILL.md](skill/SKILL.md) |

## Always

- **The skill is documentation.** `skill/SKILL.md` ships inside the binary and tells agents how to use the tool. When a command, option, config field, `--json` field, exit code, trust rule or safety rule changes, update it in the same commit as the code and the docs. The tests catch names it cites that no longer exist (commands, options, `--json` fields); new or changed behaviour is yours to check.
- Each fact lives in one place. The README stays short; details go in `docs/`.
- Users will notice the change? Add it to *Unreleased* in [CHANGELOG.md](CHANGELOG.md).
- Never delete on the destination something `deployer` did not send, unless the user asks. Never show a secret in the output, an error or a log. The user may write one in the config; the program and the docs do not do it for them, and do not refuse or warn about it.
- New behaviour comes with a test that fails without it. `go test ./...` and `go vet ./...` pass on Windows and Linux.
- Program messages, code comments and the skill are in Portuguese; the docs are in English.
- Commits and pull requests carry no AI co-author or tool footer.
- Merge, push, tag and release only when the maintainer asks.
