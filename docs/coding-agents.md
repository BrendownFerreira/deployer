# Coding agents

`deployer` comes with a short guide (a *skill*) that teaches coding agents to use it safely: plan first, show you the deletes before pushing, never write a password in the config on their own, and never force anything without asking.

```sh
deployer skill install                 # for every project, in ~/.claude/skills
deployer skill install --project       # only for the current project
deployer skill install --dir <folder>  # for another tool: writes <folder>/deployer/SKILL.md
deployer skill show                    # print it
```

The guide is in Portuguese and is part of the program, so it always matches the version you have. After updating `deployer`, run `skill install` again; a warning reminds you when the guide in `~/.claude/skills` is old (with `--project` or `--dir` there is no warning). Install it with the command instead of copying the file from this repository: the command writes the version into it, and the file here says only `dev`.

For the output an agent reads, see [Automation](automation.md) and the [`--json` reference](json-output.md).

The guide tells the agent to ask you before running `deployer trust`. See [Trust](trust.md) for why that matters.
