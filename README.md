# bot-sessions

bot-sessions adds shared agent rules to `AGENTS.md` and runs each GitHub issue through separate Claude Code sessions: issue, plan and execute.

## 1. Install

Linux or macOS:

```sh
curl -fsSL https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.sh | sh
```

Windows (PowerShell):

```powershell
irm https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.ps1 | iex
```

Then check for missing tools:

```sh
bot-sessions doctor
```

## 2. Set up a repository

```sh
bot-sessions init
git add .bot-sessions.json AGENTS.md
git commit -m "chore: add bot-sessions"
```

Keep your own rules outside the `bot-sessions:begin` and `bot-sessions:end` comments in `AGENTS.md`.

## 3. Work an issue

| You do | What happens |
|---|---|
| Describe the work in Claude Code | The agent drafts an issue and files it when you approve. |
| `bot-sessions status` | Lists the issues that can start. |
| `bot-sessions start N...` | A plan session opens for each issue without a plan. Approve each plan. |
| `bot-sessions start N...` | An execute session opens for each planned issue. Push the branch when the agent asks. |
| Push the remaining commits and merge the pull request | The issue closes. |

Each session starts fresh and reads only the issue, the plan and Git. See [Issue, plan, execute](rules.md#issue-plan-execute).

Run `bot-sessions` to list every command.

## License

[MIT](LICENSE)
