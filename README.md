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

Go puts this binary in its bin folder, which `go env GOBIN` names, or `go env GOPATH` followed by `bin` when GOBIN is empty. When both builds are installed, the one whose folder comes first on PATH runs. On Windows, Go's bin folder usually comes before `%LOCALAPPDATA%\Programs\bot-sessions`, and the build from `main` shadows the release. On Linux and macOS, `/usr/local/bin` usually comes first, and the release keeps running. `bot-sessions --version` prints `dev` for the build from `main`. `bot-sessions doctor` warns when more than one `bot-sessions` is on PATH and names the one that runs.

Check for missing tools:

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

Open a plan or execute session for each issue number:

```sh
bot-sessions start N...
```

Open a session for each issue that `bot-sessions status` lists under "Ready now":

```sh
bot-sessions start -all
```

`-all` skips an issue that already has a session. It asks before it opens more than 5 sessions, and `-yes` skips the question.

Run `bot-sessions` to list every command.

## License

[MIT](LICENSE)
