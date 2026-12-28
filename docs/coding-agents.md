# Coding agents

`deployer` comes with a short guide (a *skill*) that teaches coding agents to use it safely: plan first, show you the deletes before pushing, never write a password in the config on their own, and never force anything without asking.

```sh
deployer skill install   # asks where and for which agents
deployer skill update    # rewrites the guide where it is already installed
deployer skill show      # prints it
```

The guide is in Portuguese and is part of the program, so it always matches the version you have, and nothing is downloaded. Install it with the command instead of copying the file from this repository: the command writes the version into it, and the file here says only `dev`.

## The questions

In a terminal, `skill install` asks:

1. **Where:** for all your projects (your user folder), or only for the project in the current folder.
2. **Which agents:** a numbered list. Answer with numbers separated by commas, `todos` (all), or Enter for the ones already marked. For the user, the marked agents are the ones whose folder exists in your home. For a project, the ones that left a sign in it: the agent's folder, `CLAUDE.md`, `AGENTS.md`, `GEMINI.md` or `.github/copilot-instructions.md`.
3. **Confirm:** it lists the files it will write and waits. Answering `n` writes nothing (exit code 1).

Questions go to stderr. Stdout gets only the paths of the guides written, one per line.

## Agents and folders

`~` is your user folder (`%USERPROFILE%` on Windows). The guide is written to `<folder>/deployer/SKILL.md`.

| Agent (`--agent`) | Marked for the user when this exists | User folder | Project folder | Reference in the project |
|---|---|---|---|---|
| Claude Code (`claude`) | `~/.claude` | `~/.claude/skills` | `.claude/skills` | `CLAUDE.md` |
| Codex (`codex`) | `~/.codex` | `~/.agents/skills` | `.agents/skills` | `AGENTS.md` |
| Gemini CLI (`gemini`) | `~/.gemini` | `~/.agents/skills` | `.agents/skills` | `GEMINI.md` |
| Cursor (`cursor`) | `~/.cursor` | `~/.agents/skills` | `.agents/skills` | `AGENTS.md` |
| GitHub Copilot (`copilot`) | `~/.copilot` | `~/.agents/skills` | `.agents/skills` | `AGENTS.md`, `.github/copilot-instructions.md` |
| OpenCode (`opencode`) | `~/.config/opencode` | `~/.agents/skills` | `.agents/skills` | `AGENTS.md` |
| Devin, formerly Windsurf (`devin`) | `~/.config/devin`, `~/.codeium/windsurf` | `~/.agents/skills` | `.agents/skills` | `AGENTS.md` |
| Antigravity (`antigravity`) | `~/.gemini/config`, `~/.gemini/antigravity` | `~/.agents/skills` | `.agents/skills` | `AGENTS.md` |

Agents that share a folder get one copy. An agent that reads both folders may show the guide twice; `skill update` keeps the two the same.

## The reference in the project

For a project, `deployer` also adds a short block to the instruction files of the chosen agents, telling them to read the guide before running `deployer` or editing `deployer.json`. It sits between `<!-- deployer:skill -->` and `<!-- /deployer:skill -->`.

- Only in files that already exist; none is created. The agents find the guide by its folder anyway.
- It goes at the end of the file. Installing again replaces the block where it is. The rest of the file, its line endings and its BOM stay as they were.
- Two names for one file (a link) get one block.
- A marker counts only at the start of a line, outside a code block. A file in UTF-16, with a marker without its pair or repeated, or ending inside an open code block is left as it is, with a warning. A read-only file is an error. A link that leads out of the project is refused (exit code 1); the guide stays installed.
- Your own instruction files in the user folder are never changed.

## Options

| Option | Effect |
|---|---|
| `--global` or `--project` | Skips the first question |
| `--agent claude,codex` | Skips the second question |
| `-y`, `--yes` | Accepts the marked agents and asks nothing; with none marked, use `--agent` |
| `--no-reference` | Leaves `CLAUDE.md`, `AGENTS.md` and the others alone |
| `--dir <folder>` | For another tool: writes `<folder>/deployer/SKILL.md` and asks nothing |

Without a terminal nothing is asked. With neither `--agent` nor `-y` the guide goes to `~/.claude/skills`, or to `.claude/skills` with `--project`, and no instruction file is touched. With `--agent` or `-y` it goes to the user folders unless you pass `--project`, and then the reference is added too.

## Keeping it up to date

After updating `deployer`, run `deployer skill update`: it rewrites the guide in every folder of the table, yours and those of the current project, where it is already installed. It installs nowhere new, changes no instruction file, and does not replace a guide written by a newer `deployer`. It also leaves alone a project folder that a link takes outside the project, and a `SKILL.md` that is a link: update that one where it comes from. It does not reach a folder chosen with `--dir`: run `skill install --dir` again.

A warning tells you when a guide in one of those folders is older than the program.

For the output an agent reads, see [Automation](automation.md) and the [`--json` reference](json-output.md).

The guide tells the agent to ask you before running `deployer trust`. See [Trust](trust.md) for why that matters.
