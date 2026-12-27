# Documentation

New here? Start with the [quick start](../README.md#quick-start).

## Guides

| Guide | What it covers |
|---|---|
| [Install](install.md) | Windows, Linux, `go install`, betas, updates |
| [How deploys work](deploying.md) | Reading a plan, excluding files, what gets deleted, where the state lives |
| [Targets and login](targets.md) | SFTP, FTP and local folders; keys and passwords |
| [Permissions](permissions.md) | File and folder modes on the server |
| [Hooks, extra files and variables](hooks.md) | Commands around a deploy, the production `.env`, `${VAR}` |
| [Several projects](projects.md) | One config and one command for a site, its API and more |
| [Bringing files back](pull.md) | `deployer pull` for backups, logs and uploads |
| [Trust](trust.md) | Why `deployer` asks before using some configs |
| [Automation](automation.md) | Scripts, CI and exit codes |
| [Coding agents](coding-agents.md) | The guide for coding agents |
| [Troubleshooting](troubleshooting.md) | Messages explained, and known limits |

## Reference

- [`deployer.json`](schema.md): every field, default and rule
- [`--json` output](json-output.md): every field of the report
- [Example configs](examples)

## For contributors

- [Contributing](../CONTRIBUTING.md): build, test, code layout
- [Design notes](design/README.md): why it works this way (in Portuguese)
