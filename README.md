# bot-sessions

A Claude Code chat that files, plans and builds an issue in one go loses track of the issue's scope.

The `bot-sessions` command opens a fresh session to plan an issue and another to build it. You file the issue from any chat. A plan session writes the plan, and an execute session builds it. The issue, the plan file and Git carry the work from one session to the next. Each session stays small, and you can run as many issues side by side as your computer allows.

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
