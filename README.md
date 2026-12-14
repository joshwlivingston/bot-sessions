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

### 2. Check the tools

Run doctor in the repository. It checks the tools, whether roborev reviews the repository, and whether the repository [covers every Claude session](#cover-every-claude-session):

```sh
bot-sessions doctor
```

### 3. File an issue

Describe the change:

```sh
bot-sessions issue draft "The README skips the install step."
```

For a longer description, write it to a file and run `bot-sessions issue draft --file <path>`. A Claude Code session opens in a new tab and drafts the issue. After you approve it in the permission prompt, the session files it with `bot-sessions issue create`.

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

To approve the plan from another terminal, run `bot-sessions approve N`. The session writes each plan it shows to `plans/N.draft.md`, with the plan's hash under it in chat. `approve` prints the hash it approved, so you can check it against the plan you read. `bot-sessions approve --all` approves every plan session's plan:

```sh
bot-sessions approve N
```

The next `bot-sessions continue` or `bot-sessions start` saves the approved draft as `plans/N.md`. If the draft changed after approval, it prints both hashes and leaves the issue in planning.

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

Review the pull request that closes issue N, then squash-merge it. Merging closes issue N:

```sh
bot-sessions merge N
```

The command also accepts the pull request's number.

### 7. Clean up

Close the sessions of closed issues and remove their worktrees:

```sh
bot-sessions prune
```

## Cover every Claude session

To give every Claude session in a repository the shared rules and the guard, including sessions you open yourself, run `bot-sessions opt-in`, then review and commit `.claude/settings.json`.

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
