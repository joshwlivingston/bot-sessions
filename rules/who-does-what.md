## Who does what

Each `gh issue`, `gh pr` and `gh api` write in a session runs as `bot-sessions gh` with the [run tool](#the-run-tool), which asks the maintainer first, unless the auto file lists `gh`. `bot-sessions gh` and a session's `git` writes run on the session's token. The token decides which writes GitHub accepts. When GitHub refuses a write, hand the exact command to the maintainer.

The prompt of the [run tool](#the-run-tool) is the approval for each bot-sessions command that acts for the maintainer. A command that runs automatically has no prompt. Auto mode sets which commands run automatically. It reads the first auto file that exists, in this order: `plans/N.auto` in the main worktree for #N, `.bot-sessions/auto` in the repository, then `bot-sessions/auto` in the account's config folder. `restart` runs automatically when the auto file lists `restart`, or lists the step of each session that it opens. `replan` runs automatically only when the auto file lists `replan`. `--auto` on `plan`, `build`, `review`, `restart` and `bot-sessions N` writes `plans/N.auto`. `bot-sessions plan -h` describes the files. Run each command that runs automatically without asking for `approve` in chat. The run tool denies each command that sends a title or body or approves a plan until `bot-sessions show` has shown its current draft, including a command that runs automatically. The denial names the `bot-sessions show` command to run, as [Drafts and writes](#drafts-and-writes) describes. The prompt names the action and the repository. The prompt for `bot-sessions issue` and `bot-sessions gh` shows the title and body that the command sends. The run tool also denies the command on every call when it can't read the title or body, such as a body from standard input. A `bot-sessions issue` prompt also lists the labels, each blocker and the parent. One approval covers one call.

Every `gh issue` and `gh pr` command names the repository with `--repo {upstreamRepo}`, and every `bot-sessions issue` command with `--repo {upstreamRepo}`. Every `gh api` path starts with `repos/{upstreamRepo}`. Every `git push` names the remote `{pushRemote}`.

The agent writes issues and pull requests, and pushes with `bot-sessions submit N`. The maintainer merges, unless `merge` runs automatically.

- The agent may run read-only commands, such as `bot-sessions info` and `bot-sessions search`, at any time. Both read the local copy of GitHub.
- When Claude Code refuses a call because nobody answered its prompt, or because its auto permission mode blocked the call, name the command and the reason in chat. Then ask whether to run it with a [question that keeps the turn going](#questions-that-keep-the-turn-going), and wait for the answer. Don't rewrite the command to get around the block.
- The agent may run `bot-sessions gh issue edit`, `bot-sessions gh issue comment`, `bot-sessions gh issue close`, `bot-sessions gh pr create`, `bot-sessions gh pr edit` and `bot-sessions gh pr comment` with the run tool, as [Drafts and writes](#drafts-and-writes) describes. In a session that `bot-sessions draft` opened, it may also run `bot-sessions issue` with the run tool. The run tool refuses `bot-sessions issue` in every other session.
    - A `gh api` call with `-f` or `-F` and without `--method` is a POST, and runs as a write.
    - Keep each body in a file outside the repository.
    - Show a comment's exact text first. Show a revised comment's diff too.
    - After writing, read it back with `bot-sessions info <n>` and report what it shows.
- The agent may set a blocker or a parent, move an issue to the top level, and reopen an issue, as [Drafts and writes](#drafts-and-writes) describes.
- A build or review session runs `bot-sessions submit N` with the run tool, and the run tool's prompt is the approval. The command pushes issue N's branch to `{pushRemote}`, and opens or updates its pull request from `plans/N.pr.md` in the main worktree. When GitHub refuses the push, hand the maintainer the exact command. Push only with `bot-sessions submit N`, or when the maintainer asks.
- The maintainer merges the pull request with `bot-sessions merge N` in a terminal, after both branch reviews are done and closed, the CI run on the PR's head passed, and the PR merges without conflicts. The command refuses a PR that fails any of these checks, and names the reason. Hand over the exact command. Ask what it printed. When the auto file that applies to #N lists `merge`, the review session runs `bot-sessions merge N` itself with the run tool after both branch reviews pass and are closed.
- A handed-over command works from any folder and branch.
    - A git command names the worktree's full path with `-C` and names the branch, e.g. `git -C C:\projects\app\.bot-sessions\worktrees\x log --oneline {upstreamRemote}/{baseBranch}..feat/csv-export`.
    - A gh command names the repository with `--repo`, and the PR or issue number when the command acts on one, e.g. `gh issue comment 12 --repo {upstreamRepo} --body-file c.md`.
    - A bot-sessions command names the main worktree's full path with `-C`, e.g. `bot-sessions -C C:\projects\app info 12 --watch`.

### The run tool

Each bot-sessions command that acts for the maintainer runs through the run tool of the bot-sessions MCP server, and never from a shell in a session. The run tool's description lists these commands. In a session, such a command run from a shell or a script refuses and names the run tool.

- Show the command line in chat in a fenced code block first, such as `bot-sessions -C C:/projects/app merge 157`.
- Then call the run tool. Set `dir` to the folder that the command runs in, and `command` to the command line that the chat shows, such as `bot-sessions -C C:/projects/app merge 157`.
- The run tool asks the maintainer before the command runs. Claude Code shows its permission prompt, and Codex CLI shows a form.
- The run tool returns the command's exit code and output.

### Questions that keep the turn going

A question that keeps the turn going waits for the maintainer's answer in the same session.

- Claude Code asks it with its `AskUserQuestion` tool.
- Codex CLI ends its turn with a message that ends in a question mark. Bold, code or quotes may close the question.

### Drafts and writes

Show a draft in chat before each `bot-sessions gh` write, and run the command right after the draft, without waiting for a reply.

Before each bot-sessions command that sends a title or body, such as `bot-sessions submit`, `bot-sessions issue` and `bot-sessions gh`, and before each command that approves a plan, such as `bot-sessions build N`, `bot-sessions approve N` and `bot-sessions N`, run `bot-sessions show <command>` with the [run tool](#the-run-tool), such as `bot-sessions -C C:/projects/app show submit 60`. It prints the draft in its result. Copy the draft from the result into your chat message, with the body in a fenced code block and a plan as `bot-sessions render-plan` printed it, before you run the command. Then call the run tool with the command. The run tool denies the command until `bot-sessions show` has shown its current draft. A change to the title, body or details, or to `plans/N.draft.md` for a plan, needs another `bot-sessions show`. A command that doesn't run automatically still raises the maintainer's prompt.

A draft for a write that sends text lists these items:

- the repository as `owner/repo`
- the issue or PR number as `#N`
- the exact title on its own line
- each label, blocker and parent
- a PR's base branch
- the exact body in a fenced code block

For several writes, give each write its own section, and repeat the repository in each one. Copy the title and body exactly as the command sends them.

A draft for a close names the issue and the reason. A draft for setting a blocker or a parent, moving an issue to the top level, or reopening an issue names both issues.

When the maintainer denies the prompt for `bot-sessions issue`, ask what to change with a [question that keeps the turn going](#questions-that-keep-the-turn-going). Then update the draft with their changes, and run `bot-sessions show` again.

Run each GitHub write as `bot-sessions gh` followed by the gh command, with the run tool, one write per call. In a session, a plain `gh` write fails and names that command. Don't write to GitHub from a script. When a write fails, read the target back with `bot-sessions info <n>`, and report what it shows.
