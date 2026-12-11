# bot-sessions

bot-sessions is a workflow for coding with Claude Code. Every change goes through five steps:

1. **Issue:** you describe the change, the agent drafts the issue, you approve it in a permission prompt, and the agent files it.
2. **Plan:** a new session reads the issue and writes a plan.
3. **Execute:** another new session follows the plan and commits the code. You push the branch.
4. **Review:** roborev reviews each commit, and the agent fixes what it finds.
5. **Pull request:** you review and merge the pull request.

Planning and executing each get a new session.

## 1. Install

Linux or macOS:

```sh
curl -fsSL https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.sh | sh
```

Windows (PowerShell):

```powershell
irm https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.ps1 | iex
```

The scripts install the newest stable release. To install a named release, such as the pre-release `v0.1.0-alpha`, set `BOT_SESSIONS_VERSION` to its tag.

Linux or macOS:

```sh
curl -fsSL https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.sh | BOT_SESSIONS_VERSION=v0.1.0-alpha sh
```

Windows (PowerShell):

```powershell
$env:BOT_SESSIONS_VERSION='v0.1.0-alpha'; irm https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.ps1 | iex
```

The variable stays set in that PowerShell window. Before you install the newest stable release in the same window, run `Remove-Item Env:BOT_SESSIONS_VERSION`.

To install the newest code on `main`, use Go:

```sh
go install github.com/joshwlivingston/bot-sessions@main
```

Check for tools that are missing or too old for bot-sessions:

```sh
bot-sessions doctor
```

## 2. Set up a repository

```sh
bot-sessions init
git add .bot-sessions.json AGENTS.md .claude/settings.json
git commit -m "chore: add bot-sessions"
```

Put your own rules outside the `bot-sessions:begin` and `bot-sessions:end` comments in `AGENTS.md`.

## 3. Work on issues

See which issues are ready:

```sh
bot-sessions status
```

`-search` lists only the issues whose title contains a text, ignoring case:

```sh
bot-sessions status -search prune
```

`-label` lists only the issues with a label, ignoring case. The label's whole name must match. `-label` and `-search` together list only the issues that match both:

```sh
bot-sessions status -label bug
```

Open a plan or execute session for each issue number:

```sh
bot-sessions start N...
```

Each N is an issue number or a pull request number. A pull request number names the issues in the repository that the pull request closes. `bot-sessions end N...` accepts the same numbers.

Open a session for each issue that `bot-sessions status` lists under "Ready now":

```sh
bot-sessions start -all
```

`-all` skips an issue that already has a session. It asks before it opens more than 5 sessions, and `-yes` skips the question.

Run `bot-sessions` to list every command, and `bot-sessions <command> -h` for a command's usage.

## License

[MIT](LICENSE)
