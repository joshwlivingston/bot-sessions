## Who does what

Approval is the maintainer's yes in the Claude Code permission prompt that a GitHub write raises. Guard asks for every write, and the prompt is the only approval. Run each write without asking for `approve` in chat. The maintainer reads each write's full title and body in its draft in chat. When `bot-sessions` is on the PATH, the prompt names the action, the repository and the issue or PR number. The prompt starts with a warning when the current turn's chat lacks the write's title or body. Guard denies a write whose title or body it can't read. A `bot-sessions issue create` prompt also lists the labels, each blocker and the parent. One approval covers one command.

Send each set of related writes as one command, joined with `&&`. The prompt lists every write with its action, repository and number.

Before a write that sends text, show its draft in chat. The draft lists these items:

- the repository as `owner/repo`
- the issue or PR number as `#N`
- the exact title on its own line
- each label, blocker and parent
- a PR's base branch
- the exact body in a fenced code block

For several writes, give each write its own section, and repeat the repository in each one. Run the command without waiting for a reply. Copy the title and body exactly as the command sends them.

When the maintainer denies the prompt for a write that sends text, ask what to change with a question that keeps the turn going, such as Claude Code's `AskUserQuestion` tool. Then show the whole draft again with their changes.

Run GitHub writes as plain `gh` or `bot-sessions issue create` commands in the Bash or PowerShell tool, so the prompt can show them. Don't write to GitHub from a script. When a command with several writes fails, read each target back with `gh issue view` or `gh pr view`, and report which writes ran and which were skipped.

Every `gh issue` and `gh pr` command names the repository with `--repo {upstreamRepo}`, and every `bot-sessions issue create` command with `--repo {upstreamRepo}`. Every `gh api` path starts with `repos/{upstreamRepo}`. Every `git push` names the remote `{pushRemote}`.

The agent writes issues and pull requests. The maintainer pushes and merges.

- Without approval, the agent may run read-only commands: `gh issue list`, `gh issue view`, `gh pr list`, `gh pr view`, `gh run list`, `gh run view`, `gh repo view`, and `gh api --method GET`. A `gh api` call with `-f` or `-F` and without a method is a POST.
- With approval, the agent may run `gh issue edit`, `gh issue comment`, `gh issue close`, `gh pr create`, `gh pr edit` and `gh pr comment`. In a session that `bot-sessions draft` opened, it may also run `bot-sessions issue create`. Guard blocks `bot-sessions issue create` and `gh issue create` in every other session.
    - Keep the approved body in a file outside the repository.
    - Show a comment's exact text first. Show a revised comment's diff too.
    - Before closing an issue, name it and the reason.
    - After writing, read it back with `gh issue view` or `gh pr view` and report what it shows.
    - If the token can't write, hand over the exact command.
- Setting a blocker or a parent, moving an issue to the top level, and reopening an issue each need approval, as a close does. Name both issues first.
- The maintainer runs `bot-sessions submit N` in a terminal. The command pushes issue N's branch to `{pushRemote}`, and opens or updates its pull request from the review session's draft. The maintainer merges the pull request with `bot-sessions merge N` in a terminal, after its branch review is done and closed. Hand over the exact command. Ask what it printed. Push only when the maintainer asks.
- A handed-over command works from any folder and branch.
    - A git command names the worktree's full path with `-C` and names the branch, e.g. `git -C C:\projects\app\.claude\worktrees\x log --oneline {upstreamRemote}/{baseBranch}..feat/csv-export`.
    - A gh command names the repository with `--repo`, and the PR or issue number when the command acts on one, e.g. `gh pr checks 12 --repo {upstreamRepo} --watch`.
