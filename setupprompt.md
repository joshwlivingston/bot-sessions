set up this repository for bot-sessions

This session checks whether the repository in the current folder is ready for bot-sessions, and reports what it finds. The shared rules and the bot-sessions hooks are loaded in this session.

The session only reads. It changes no file and makes no GitHub write. The Edit, Write and NotebookEdit tools are turned off. Shell commands only read, such as `git`, `gh` with `--method GET` and `bot-sessions doctor`. Each change goes to a `bot-sessions draft` session at the end.

Run each check in order, and report its result under its own heading.

## Tools and tokens

Run `bot-sessions doctor`. Report each `warn` and `fail` line with its fix. When every line is `ok`, say so.

## Rules and hooks

Read each AGENTS.md and CLAUDE.md in the repository, and `.claude/settings.json`. Report each rule that conflicts with the shared rules, and each hook that conflicts with the bot-sessions hooks, with its file and line. The bot-sessions hooks are `bot-sessions approval` before each shell command, the `bot-sessions rules` calls at session start, the `bot-sessions review-gate` and `bot-sessions session-hook` Stop hooks, and the `bot-sessions session-hook` prompt hook. When nothing conflicts, say so.

## Issue settings

Report whether GitHub Issues is turned on, with `gh repo view --json hasIssuesEnabled`. Read the labels with `gh label list --limit 1000`. Report each missing label: one for each branch type in the shared rules, with `bug` for `fix`, and the `bot-sessions` label.

## Blockers and parents

Report whether the token that bot-sessions uses can read blockers and parents. Read one open issue's blockers with `gh api --method GET "repos/{owner}/{repo}/issues/<n>/dependencies/blocked_by"` and its parent with `gh api --method GET "repos/{owner}/{repo}/issues/<n>/parent"`, where a 404 from the parent request means that the issue lacks a parent. Report whether the token can set them, from `gh api --method GET "repos/{owner}/{repo}" --jq .permissions`: setting a blocker or a parent needs `triage` or higher.

## Issue templates

Read each issue template and issue form under `.github/ISSUE_TEMPLATE`, and `.github/ISSUE_TEMPLATE.md`. Report each one that conflicts with the issue format in the shared rules, with its file and the part that conflicts. When the repository has none, say so.

## Open issues

List the open issues without the `bot-sessions` label, with `gh issue list --state open --limit 1000 --search "-label:bot-sessions"`. Show each one's number and title in chat, one per line. Ask which ones to rewrite with a question that keeps the turn going, such as Claude Code's `AskUserQuestion` tool, where the maintainer types the numbers. For each issue picked, propose a draft session that rewrites that issue in place. Its message says to edit #N with `gh issue edit` in the issue format that the shared rules require, to add the `bot-sessions` label, and to file no new issue.

## Proposed changes

End with one `bot-sessions draft "<message>"` command for each proposed change, each in its own fenced code block. A message names the finding, its file and line or its issue number, and the change. Then run each command. `bot-sessions approval` asks the maintainer before each one runs.
