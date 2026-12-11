# bot-sessions

bot-sessions is a workflow for coding with Claude Code. Every change goes through five steps:

1. **Issue:** you describe the change, and the agent files the issue after you approve it.
2. **Plan:** a new session reads the issue and writes a plan.
3. **Execute:** another new session follows the plan and commits the code.
4. **Review:** roborev reviews each commit, and the agent fixes what it finds.
5. **Pull request:** you push the branch, then review and merge the pull request.

## 1. Install

Linux or macOS:

```sh
curl -fsSL https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.sh | sh
```

Windows (PowerShell):

```powershell
irm https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.ps1 | iex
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

Open a plan or execute session for each issue number:

```sh
bot-sessions start N...
```

Run `bot-sessions <command> -h` for a command's usage.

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
