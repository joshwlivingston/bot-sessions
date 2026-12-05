# bot-sessions

bot-sessions is a workflow for changing code with Claude Code. Every change goes through five steps:

1. **Issue:** you describe the change, and the agent files it as a GitHub issue.
2. **Plan:** a new session reads the issue and writes a plan.
3. **Execute:** another new session follows the plan and commits the code.
4. **Review:** roborev reviews each commit, and the agent fixes what it finds.
5. **Pull request:** you push the branch and merge the pull request.

Each session does one step. You can run as many changes at once as your computer can handle.

## 1. Install

Linux or macOS:

```sh
curl -fsSL https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.sh | sh
```

Windows (PowerShell):

```powershell
irm https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.ps1 | iex
```

Check for missing tools:

```sh
bot-sessions doctor
```

## 2. Set up a repository

```sh
bot-sessions init
git add .bot-sessions.json AGENTS.md
git commit -m "chore: add bot-sessions"
```

Put your own rules outside the `bot-sessions:begin` and `bot-sessions:end` comments in `AGENTS.md`.

## 3. Work on issues

| You do | Result |
|---|---|
| Describe the work in Claude Code | The agent drafts an issue and files it after you approve the draft. |
| `bot-sessions status` | Shows which issues are ready. |
| `bot-sessions start N...` | Opens a plan session for each unplanned issue and an execute session for each planned issue. |
| Push and merge the pull request | The issue closes. |

The rules describe each step in [Issue, plan, execute](rules.md#issue-plan-execute).

Run `bot-sessions` to list every command.

## License

[MIT](LICENSE)
