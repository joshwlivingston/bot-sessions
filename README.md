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

For a longer description, write it to a file and run `bot-sessions issue draft --file <path>`. A Claude Code session opens in a new tab and drafts the issue. When the message describes issues linked by a blocker or by a parent, the session drafts each one. After you approve each issue in the permission prompt, the session files it with `bot-sessions issue create`.

### 4. Plan the issue

See which issues are ready:

```sh
bot-sessions status
```

Open a plan session for issue N:

```sh
bot-sessions start N
```

The session reads the issue, shows a plan and writes it to `plans/N.draft.md`. It ends the plan with one command, which approves the plan and opens the execute session:

```sh
bot-sessions build N
```

`bot-sessions build`, `bot-sessions continue` and `bot-sessions start` save the approved draft as `plans/N.md`. A draft that changed after approval leaves the issue in planning until you run `bot-sessions approve N` again. `bot-sessions approve --all` approves every plan session's plan. `bot-sessions build --all` approves every plan session's plan and opens each execute session.

### 5. Execute the plan

Run the same command again to open an execute session:

```sh
bot-sessions start N
```

To open an execute session for every plan session whose plan is saved, run `bot-sessions continue --all`. `bot-sessions continue N` does the same for the named issues:

```sh
bot-sessions continue --all
```

The session follows the plan and commits each step. roborev reviews each commit, and the agent fixes what it finds. The session ends with the command that reviews the branch.

### 6. Review the branch

Open a review session on issue N's branch:

```sh
bot-sessions review N
```

The command also accepts the pull request's number. It ends a running execute session of the issue and keeps its worktree. When the worktree is gone, it checks out the branch of the open pull request that closes the issue.

roborev reviews the branch against the issue. The review lists each acceptance criterion that the branch leaves unmet, and each change that matches no criterion. The agent fixes each finding in a new commit or declines it with a reason. It asks for a new review after each new commit. The agent then asks you to push the branch, and opens a pull request after you approve it.

### 7. Merge the pull request

Review the pull request that closes issue N, then squash-merge it. Merging closes issue N:

```sh
bot-sessions merge N
```

The command also accepts the pull request's number. It refuses a pull request until the review that `bot-sessions review N` starts on its head commit is closed.

### 8. Clean up

Close the sessions of closed issues and remove their worktrees:

```sh
bot-sessions prune
```

## Restart a session

To close an issue's session and open a new one in its place, run:

```sh
bot-sessions restart N
```

The new session starts a new conversation in the same worktree and mode. The worktree's branch, commits and uncommitted files stay as they are. A session that already stopped, for example after the machine restarted, restarts too. To open the new session in another mode, add `--mode plan` or `--mode execute`. Like `start` and `end`, `restart` accepts several numbers, and a pull request number names the issues that the pull request closes.

Run `restart` outside the worktrees that it restarts, because closing a session ends the programs in its tab.

## Cover every Claude session

To give every Claude session in a repository the shared rules and the guard, including sessions you open yourself, run `bot-sessions opt-in`, then review and commit `.claude/settings.json`. To change the rules, see [Override and add rules topics](#override-and-add-rules-topics).

## Override and add rules topics

The shared rules are split into topics, and `bot-sessions rules TOPIC` prints one. You can replace a topic or add topics of your own at three levels. The levels win in table order, so a repo file beats a user file, and a user file beats a machine file:

| Level | Folder |
|---|---|
| repo | `.bot-sessions/rules` in the repository, committed |
| user | `bot-sessions/rules` in your config folder, such as `%AppData%\bot-sessions\rules` on Windows and `~/.config/bot-sessions/rules` on Linux |
| machine | `%ProgramData%\bot-sessions\rules` on Windows and `/etc/bot-sessions/rules` elsewhere |

Each level's folder holds two folders:

- `override/TOPIC.md` replaces the whole built-in topic. An empty file turns the topic off.
- `added/NAME.md` adds a topic. Added topics load after the built-in topics, sorted by name. Prefix the names, such as `10-security.md`, to set the order. A file replaces one with the same name at a later level in the table, and an empty file hides that name. Up to 10 added topics load.

Placeholders such as `{upstreamRepo}` are filled in for both kinds.

To start from a built-in topic, export it and edit the file:

```sh
bot-sessions rules export tests --level repo
```

The exported file starts with a line that holds the built-in topic's hash. `bot-sessions rules` leaves that line out. Export refuses to overwrite a file.

To see each topic and the level its text comes from, run `bot-sessions rules list`.

Adding or removing a topic leaves `.claude/settings.json` as it is.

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
