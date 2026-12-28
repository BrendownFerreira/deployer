# Trust

A `deployer.json` can do more than copy files. It can run commands, send files from outside the project and read environment variables. If you cloned a project from someone else, its config could do that on your machine.

So, before using a config like that, `deployer` shows what it can do and asks:

```
Confiar neste deployer.json? [s/N]
```

"Trust this deployer.json?" Read the summary, and answer `y` only if you agree with everything in it.

- The answer is remembered for that file, on that machine.
- Any edit to the file, or to one in an `env_file`, makes it ask again.
- `--yes` does not answer this question.

## Which configs need it

A config needs trust when it has any of these:

- `hooks`, `files`, `send_as`, `symlinks`, `permissions.owner` or `pull`
- `${VAR}` in `source`, in a target, or in the `exclude`, `send_as` or `hooks` of a project. In the `exclude` at the top it does not count
- `password_env`, `password_file` or `passphrase_file`
- `env_file`
- a target of type `local`
- a `source`, or the `path` of a [project](projects.md), outside the folder of `deployer.json`
- a `key_file` or `key` on a network path, on Windows

A plain SFTP target, like the one in the [quick start](../README.md#quick-start), needs none.

## Scripts and CI

Without a terminal, or with `--json`, there is no question. The command stops with exit code 2 and this message:

```
erro: config: deployer.json não confiável: revise-o e rode deployer trust -c "deployer.json"
```

"Not trusted: review it and run `deployer trust`." That command records your trust without asking.

In CI, run `deployer trust` only on code that was already reviewed, such as the main branch. **Never run it on pull requests from other people:** there, the config is theirs, and you would be approving it unread.

## What trust does not check

- Where a plain `host` points. A target with nothing from the list above is not in the summary, and it still receives your files.
- The scripts your hooks call. If they change, there is no new question.
- The content of the files listed in `files` or `send_as`, only their paths.
- The values in `env_file`. The summary names the file, but does not show them: open it and check.
- The `.git` folder that came with the project. `pull` asks git what is ignored, and the git config in that folder can point to a file on another machine, which makes your computer connect to it.

`validate` and `explain` never ask, because they run nothing.

The record is a file called `trust.json`, in the [state folder](deploying.md#where-the-history-is-kept) of your machine.
