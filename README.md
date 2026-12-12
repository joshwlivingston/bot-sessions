# bot-sessions

bot-sessions is a workflow for coding with Claude Code. Each change goes from an issue to a plan, then to code and a merged pull request.

## Quickstart

### 1. Install

Linux or macOS:

```sh
curl -fsSL https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.sh | sh
```

Windows (PowerShell):

```powershell
irm https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.ps1 | iex
```

### 2. Set up a repository

```sh
bot-sessions init
```

Check the tools and the repository setup:

```sh
bot-sessions doctor
```

### 3. File an issue

Open Claude Code in the repository and describe the change. The agent drafts an issue. After you approve it in the permission prompt, the agent files it with `bot-sessions issue create`.

### 4. Plan the issue

See which issues are ready:

```sh
bot-sessions status
```

Open a plan session for issue N:

```sh
bot-sessions start N
```

The session reads the issue and shows a plan. After you approve the plan, the session saves it as `plans/N.md`.

### 5. Execute the plan

Run the same command again to open an execute session:

```sh
bot-sessions start N
```

To open an execute session for every plan session whose plan is saved, run `bot-sessions continue --all`. `bot-sessions continue N` does the same for the named issues:

```sh
bot-sessions continue --all
```

The session follows the plan and commits each step. roborev reviews each commit, and the agent fixes what it finds. The agent then asks you to push the branch, and opens a pull request after you approve it.

### 6. Merge the pull request

Review pull request P, then squash-merge it. Merging closes issue N:

```sh
gh pr merge P --squash
```

### 7. Clean up

Close the sessions of closed issues and remove their worktrees:

```sh
bot-sessions prune
```

## Where sessions get the rules

- `bot-sessions init` adds SessionStart hooks to `.claude/settings.json`. Each hook runs `bot-sessions rules N` for one part of the shared rules.
- Each Claude Code session in the repository gets the shared rules from the installed bot-sessions. The rules name the repository's remotes, base branch and plan folder.
- The upstream remote is `upstream` when the clone has one, and `origin` otherwise. Branches push to `fork` when the clone has that remote, and to `origin` otherwise.
- The hooks run only when bot-sessions is on the PATH. Without it, a session starts without the shared rules.
- `AGENTS.md` holds the repository's own rules. Where `AGENTS.md` and the shared rules differ, `AGENTS.md` wins.
- After you update bot-sessions, run `bot-sessions sync` in each repository.

## Install a specific version

To install a named release, such as the pre-release `v0.2.2-alpha`, pass its tag to the script.

Linux or macOS:

```sh
curl -fsSL https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.sh | sh -s -- v0.2.2-alpha
```

Windows (PowerShell):

```powershell
& ([scriptblock]::Create((irm https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.ps1))) v0.2.2-alpha
```

To install a branch or a commit, name it after `@`, such as `@main` or `@a2046e7`:

```sh
go install github.com/joshwlivingston/bot-sessions@main
```

## License

[MIT](LICENSE)
