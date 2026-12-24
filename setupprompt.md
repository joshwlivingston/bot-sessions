set up this repository for bot-sessions

This session checks whether the repository in the current folder is ready for bot-sessions, and reports what it finds. The shared rules and the bot-sessions hooks are loaded in this session.

The session only reads. It changes no file and makes no GitHub write. Shell commands only read, such as `git`, `gh` with `--method GET` and `bot-sessions doctor`. The exception is `bot-sessions refresh`, which fills the local copy of GitHub that [Open issues](#open-issues) reads. The one write request is the one in [Blockers and parents](#blockers-and-parents). It runs as `bot-sessions gh` with the run tool, and GitHub refuses it before it writes. Each change goes to a `bot-sessions draft` session at the end.

Run each check in order, and report its result under its own heading.

## Tools and tokens

Run `bot-sessions doctor --agent {{agent}}`. Report each `warn` and `fail` line with its fix. When every line is `ok`, say so.

## Rules and hooks

Read each AGENTS.md and CLAUDE.md in the repository, `.claude/settings.json`, `.mcp.json`, `.codex/config.toml` and `.codex/hooks.json`. Report each rule that conflicts with the shared rules, and each hook that conflicts with the bot-sessions hooks, with its file and line. The bot-sessions hooks run these commands:

- `bot-sessions approval` shows each call of the run tool of the bot-sessions MCP server in the permission prompt. The run tool runs each bot-sessions command that acts for the maintainer.
- `bot-sessions rules` loads the shared rules when a session starts.
- `bot-sessions review-gate` keeps a turn going while a review on the branch is unfinished.
- `bot-sessions session-hook` marks the session ready when a turn ends with the step's work done, and unready when the maintainer sends a message.

When nothing conflicts, say so.

## Issue settings

Report whether GitHub Issues is turned on, with `gh repo view --json hasIssuesEnabled`. Read the labels with `gh label list --limit 1000`. Report each missing label: one for each branch type in the shared rules, with `bug` for `fix`, and the `bot-sessions` label.

## Blockers and parents

Report whether the token that bot-sessions uses can read and set blockers and parents. Reading them needs read access to issues, and setting them needs write access to issues.

- When the `bot-sessions doctor` report has a `bot token` line, bot-sessions uses the token in `BOT_SESSIONS_GH_TOKEN`. Report its access to issues from that line. The session's own `gh` commands use a different token, so they leave that token untested.
- Otherwise, bot-sessions uses the session's token. Read one open issue's blockers with `gh api --method GET "repos/{owner}/{repo}/issues/<n>/dependencies/blocked_by"` and its parent with `gh api --method GET "repos/{owner}/{repo}/issues/<n>/parent"`, where a 404 from the parent request means that the issue lacks a parent. Test write access to issues with the request that `bot-sessions doctor` sends: save `{}` in a file outside the repository, and run `bot-sessions gh api --include --method POST "repos/{owner}/{repo}/issues" --input <path>` with the run tool of the bot-sessions MCP server. The body lacks a title. GitHub checks the token's access before the body, and refuses the request without creating an issue. A 422 answer means that the token can set blockers and parents. A 403 or 404 answer means that it can't. Report any other answer, or a 403 whose message names a rate limit, as unknown access, with the answer's status and message.
- When the doctor line says that it can't read the token's access, report each access that the session's own requests leave untested as unknown, with the line's reason. The requests test only the session's token.

## Issue templates

Read each issue template and issue form under `.github/ISSUE_TEMPLATE`, and `.github/ISSUE_TEMPLATE.md`. Report each one that conflicts with the issue format in the shared rules, with its file and the part that conflicts. When the repository has none, say so.

## Open issues

List the open issues without the `bot-sessions` label, with `bot-sessions search --state open --no-label bot-sessions`. When the command reports that the local copy lacks the repository, run `bot-sessions refresh`, then run `bot-sessions search` again. Show each one's number and title in chat, one per line. Ask which ones to rewrite with a question that keeps the turn going, as the shared rules define it, where the maintainer types the numbers. For each issue picked, propose a draft session that rewrites that issue in place. Its message says to edit #N with `bot-sessions gh issue edit`, run with the run tool, in the issue format that the shared rules require, to add the `bot-sessions` label, and to file no new issue.

## Proposed changes

End with one `bot-sessions draft "<message>"` command for each proposed change, each in its own fenced code block. A message names the finding, its file and line or its issue number, and the change. Then run each command with the run tool of the bot-sessions MCP server, which asks the maintainer before each one runs.
