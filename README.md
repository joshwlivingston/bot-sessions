# bot-sessions

bot-sessions is a harness that guides Claude Code through a fixed workflow. Each GitHub issue moves through three steps in order: capture, plan and execute. The capture step files the issue from any session. The plan and execute steps each run in their own session and do one job. You can work on as many issues at once as your computer can run.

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

Each session reads only the issue, the plan and Git. See [Issue, plan, execute](rules.md#issue-plan-execute).

Run `bot-sessions` to list every command.

## License

[MIT](LICENSE)
