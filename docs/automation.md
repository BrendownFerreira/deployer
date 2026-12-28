# Automation

How to run `deployer` in scripts and CI.

## The short version

```sh
deployer validate --target prod
deployer trust                  # only for reviewed code: see below
deployer push --target prod --yes
```

- `--yes`, or `-y`, answers the `push` or `pull` question. Without a terminal and without `--yes`, they stop with an error instead of waiting.
- `deployer trust` is needed only for [some configs](trust.md#which-configs-need-it). Never run it on pull requests from other people.
- `deployer push --yes` sends [every project](projects.md). Name the ones you want, or use `--target`.
- The update check is off when the `CI` variable is set.

## Secrets and server key

Give the CI job the password or key as a secret:

- **Password:** put it in the variable named by `password_env`, or write it to the file in `password_file`.
- **Key:** write it to a file and put the path in `DEPLOYER_SSH_KEY`. If the target has `key_file`, write the file at that path instead: a key file that does not exist is an error.
- **Server key:** connect once from your computer and check the fingerprint. Then save the output of `ssh-keygen -F example.com` as a secret (`ssh-keygen -F "[example.com]:2222"` for another port), and write it to `~/.ssh/known_hosts` in the job. Avoid `--accept-new-host` in CI: a fresh machine would accept any server.

For FTP, set [`state_dir`](deploying.md#where-the-history-is-kept). A CI machine starts empty, so without it every push would be a first deploy.

## Example: GitHub Actions

Change the version to the [latest release](https://github.com/BrendownFerreira/deployer/releases/latest). A fixed version keeps an update from changing your deploys.

```yaml
name: deploy
on:
  push:
    branches: [main]
permissions:
  contents: read
concurrency: deploy-prod
jobs:
  deploy:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
      - uses: actions/setup-go@v7
        with:
          go-version: "1.27.x"
      - run: go install github.com/BrendownFerreira/deployer/cmd/deployer@v0.2.0
      - name: Deploy
        env:
          SSH_KEY: ${{ secrets.SSH_KEY }}
          KNOWN_HOSTS: ${{ secrets.KNOWN_HOSTS }}
          DEPLOYER_SSH_KEY: /home/runner/.ssh/deploy_key
        run: |
          mkdir -p ~/.ssh
          (umask 077; printf '%s\n' "$SSH_KEY" > "$DEPLOYER_SSH_KEY")
          printf '%s\n' "$KNOWN_HOSTS" >> ~/.ssh/known_hosts
          deployer trust
          deployer push prod --yes
```

v0.2.0, pinned here, reads the [simple format](schema.md#simple-format): `prod` is a target.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Success |
| 1 | Error: network, login, a failed file or command, a `pull` conflict or refused name, or you answered no to `Aplicar?` or `Baixar?` |
| 2 | Something wrong in the config or in the command line, including a config that is not trusted, or that you refused to trust |
| 3 | Another push is using the target |

## Reading the result

Add `--json` to get one JSON object instead of text. `push` and `pull` then need `--yes`:

```sh
deployer plan --json
deployer push --yes --json
```

Check the exit code first, then `error` and `result.failed`. The [`--json` reference](json-output.md) describes every field.
