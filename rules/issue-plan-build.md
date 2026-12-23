## Draft, plan, build, review

All work goes through GitHub issues and pull requests. Each issue passes through four sessions, in this order: draft, plan, build and review. Each session works from the issue, the plan file and git, without another session's chat history.

N is the issue's number on GitHub.

Each session ends with the command that opens the next step. The session shows the command in a fenced code block and runs it in the same turn with the [run tool](#the-run-tool). The run tool asks the maintainer before the command runs, unless the command runs automatically. When the maintainer denies the prompt for this command, the turn ends with the command in a fenced code block. When a turn's last message shows a hand-off command in a code block, and bot-sessions lacks a record of it, a Stop hook keeps the turn going once.

1. The capture step happens during other work. A finding outside the task goes to `bot-sessions draft`, which opens a new session that drafts an issue, or a set of linked issues, and files them after [approval](#who-does-what). See [Incidental findings](#incidental-findings). The work continues. The session that sends the finding doesn't plan or start the issues that the draft session files.
2. The draft step is a new session, started with `draft an issue`. The text after `Message:` is the finding. The session drafts and files one issue, or one set of issues that blockers or parent links join.
    - Search existing issues, as [Before presenting an issue](#checklists) describes. Name each issue that covers part of the message, and leave that part out of the set. If one covers the whole message, stop.
    - When the message holds more than one issue, propose the split before drafting, naming each issue and link. Confirm it with a [question that keeps the turn going](#questions-that-keep-the-turn-going).
    - Send each unlinked finding to its own `bot-sessions draft` session.
    - Write each title, label and body as [Issues](#issues) describes.
    - Before showing the drafts, ask each question about [behavior or product](#issues) with a [question that keeps the turn going](#questions-that-keep-the-turn-going). Write each answer into the desired outcome or the acceptance criteria.
    - Check dependencies as [Choosing the next issue](#checklists) describes. Pass each blocker that [Issues](#issues) names with `--blocked-by <n>`, and the parent with `--parent <n>`. When an existing issue depends on a new one, add the blocker after filing, with the `bot-sessions gh api` command in [Issues](#issues).
    - Run the [Before presenting an issue](#checklists) checklist for each issue.
    - After the last answer, save each body in a file outside the repository. File each blocker and each parent before the issues that depend on it, with one `bot-sessions issue` per issue, each run with the [run tool](#the-run-tool). Pass the numbers that earlier commands printed with `--blocked-by` and `--parent`.
    - Show each draft as [Who does what](#who-does-what) describes, and run its `bot-sessions issue` without waiting for a reply.
    - The session ends after it files the last issue in its set.
        - Follow each new issue's open blockers, and their open blockers, until each path reaches an open issue that [Choosing the next issue](#checklists) would pick, or one that `bot-sessions status` lists as in progress. Among the new issues and the issues that end each path, show the plan command for each one that [Choosing the next issue](#checklists) would pick, with the main worktree's full path, such as `bot-sessions -C C:\projects\app plan 126`, and run it with the [run tool](#the-run-tool). An issue in progress gets no plan command.
        - Then show one queue command with the main worktree's full path, such as `bot-sessions -C C:\projects\app queue 127 128`, and run it with the run tool. It names each new issue with an open blocker, and each open blocked issue on the paths from a new issue to its blockers. The queue runs each issue's next step after its blockers and sub-issues close. A new issue without open blockers stays off the queue.
        - Don't plan the issues.
3. The plan step is a new session, started with `plan N`. It only plans.
    - Read #N's body, comments, parent, sub-issues and blockers. Read the repository's rules.
    - When #N changed after `plans/N.md` was saved, the session's first prompt lists each change. Check each listed change against the plan. Revise `plans/N.json` for each change that affects the plan, and name each change that leaves the plan as it is. When `plans/N.md` exists and the first prompt lacks the list, compare the plan with #N as it is now, and revise `plans/N.json`.
    - A plan session that `restart` opened has a reason in its first prompt. It revises `plans/N.json` for that reason. After `replan`, `plans/N.md` and `plans/N.json` are gone, and the session writes a new plan.
    - If [Choosing the next issue](#checklists) would skip #N, name the dependency. If the dependency isn't recorded as a blocker, show the blocker's draft and add it, as [Drafts and writes](#drafts-and-writes) describes. Then stop.
    - If an answer would change the plan, ask and wait.
    - Write the plan as a form in `plans/N.json` in the main worktree: the first folder that `git worktree list` prints, or in a bare repository the worktree on the default branch. A session in a linked worktree writes it there too. `bot-sessions render-plan -h` shows the form's fields.
    - Each time you write the form, run `bot-sessions render-plan N`. It writes `plans/N.draft.md` and prints the plan. Then run `bot-sessions show build N` with the [run tool](#the-run-tool), such as `bot-sessions -C C:\projects\app show build 60`. It prints the plan in its result. Copy the plan from the result into your chat message as printed. The run tool denies `bot-sessions build N`, `bot-sessions approve N` and `bot-sessions N` until `bot-sessions show` shows the text of `plans/N.draft.md`. Don't use the agent's plan mode.
    - When `render-plan` names a field, fix that field in `plans/N.json` and run `render-plan` again.
    - The plan refers to #N. It never rewrites #N.
    - Change nothing in the repository. Don't create a worktree, branch or commit, and don't edit code or docs. In the repository, `plans/N.json` is the only file that the session writes. Only `render-plan` writes `plans/N.draft.md`. A plan session never writes `plans/N.md`.
    - Send a new issue to `bot-sessions draft`, as [Incidental findings](#incidental-findings) describes. Run each other GitHub change, such as an edit to another issue, as [Drafts and writes](#drafts-and-writes) describes. Don't create a new label.
    - End each plan you show with one command in a fenced code block, never in prose, and run it, as [Draft, plan, build, review](#draft-plan-build-review) describes. The command approves the plan and opens the build session. It names the main worktree's full path with `-C`, such as:

        ```
        bot-sessions -C C:\projects\app build 60
        ```

    - `bot-sessions approve N` and `bot-sessions build N` are the only ways to approve a plan. When the maintainer replies "approved" or similar, show the command in a fenced code block again and run it with the [run tool](#the-run-tool). Don't save the plan. See [Implementation plans](#implementation-plans).
4. The build step is a new session, started with `build N`.
    - Read `plans/N.md` in the main worktree and #N. If the plan file is missing, say so and stop. Don't plan in the build session.
    - Follow [Branch, commit, review, merge](#branch-commit-review-merge).
    - If the plan is wrong in a way that changes scope, ask the maintainer with a [question that keeps the turn going](#questions-that-keep-the-turn-going). After a yes, show `bot-sessions -C <main worktree> restart N --mode plan --reason "<what is wrong>"` in a fenced code block and run it with the [run tool](#the-run-tool). Don't re-plan.
5. The review step is a new session, started with `review N`. Follow [Branch review](#branch-review).
