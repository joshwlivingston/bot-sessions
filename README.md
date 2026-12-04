# bot-sessions

bot-sessions helps you direct Claude Code through GitHub issues and pull requests. It adds shared agent rules to a repository's `AGENTS.md` and opens a separate Claude Code session for each step of an issue: issue, plan and execute.

## Install

On Linux or macOS, run:

```sh
curl -fsSL https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.sh | sh
```

On Windows, run this in PowerShell:

```powershell
irm https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.ps1 | iex
```

Then run `bot-sessions doctor`. It lists the tools that bot-sessions uses, such as Git, the GitHub CLI and Claude Code, and prints the command that installs or sets up each missing one.

## Set up a repository

In the repository, run:

```console
$ bot-sessions init
created .bot-sessions.json
added shared rules to AGENTS.md
```

Commit `.bot-sessions.json` and `AGENTS.md`. Keep your repository's own rules outside the `bot-sessions:begin` and `bot-sessions:end` comments.

## Work an issue

The shared rules split each issue into three Claude Code sessions. Each session starts fresh and reads only the issue, the plan file and Git. The [Issue, plan, execute](rules.md#issue-plan-execute) section of the rules describes each session.

1. In a Claude Code session, describe the work. The agent drafts an issue and files it after you approve the title and body.
2. Run `bot-sessions status` to see which issues can start.
3. Run `bot-sessions start N`, where N is the issue's number. A plan session opens.
4. In the plan session, approve the plan. The agent saves it as `plans/N.md`.
5. Run `bot-sessions start N` again. An execute session opens. The agent commits on a branch and asks you to push it, then opens a draft pull request.
6. Push the remaining commits and merge the pull request.

## More commands

Run `bot-sessions` without arguments to list every command.

## License

bot-sessions uses the [MIT License](LICENSE).
