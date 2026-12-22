## Draft, plan, build, review

All work goes through GitHub issues and pull requests. Each issue passes through four sessions, in this order: draft, plan, build and review. Each session works from the issue, the plan file and git, without another session's chat history.

N is the issue's number on GitHub.

Each session ends with the command that opens the next step. The session shows the command in a fenced code block and runs it in the same turn. `bot-sessions approval` asks the maintainer before the command runs, unless the command runs automatically. When the maintainer denies the prompt for this command, the turn ends with the command in a fenced code block. When a turn's last message shows a hand-off command in a code block, and bot-sessions lacks a record of it, a Stop hook keeps the turn going once.

1. The capture step happens during other work. A finding outside the task goes to `bot-sessions draft`, which opens a new session that drafts an issue, or a set of linked issues, and files them after [approval](#who-does-what). See [Incidental findings](#incidental-findings). The work continues. The session that sends the finding doesn't plan or start the issues that the draft session files.
2. The draft step is a new session, started with `draft an issue`. The text after `Message:` is the finding. The session drafts and files one issue, or one set of linked issues. In a linked set, each issue is linked to another issue in the set by a blocker, or by a parent and sub-issue.
    - Search existing issues for one that covers the message, as [Before presenting an issue](#checklists) describes. If one covers the whole message, name it and stop. If one covers part of it, name it and leave that part out of the set.
    - When the message holds more than one issue, propose the split before drafting. Name each issue and each link inside the set. Ask the maintainer to confirm it with a question that keeps the turn going, such as Claude Code's `AskUserQuestion` tool.
    - Keep each unlinked finding out of the set. Send it to its own `bot-sessions draft` session.
    - Write each title, label and body as [Issues](#issues) describes.
    - Ask the maintainer each question about [behavior or product](#issues) with a question that keeps the turn going, such as Claude Code's `AskUserQuestion` tool. Ask before showing the drafts. Write each answer into the desired outcome or the acceptance criteria.
    - Check dependencies with each item under [Choosing the next issue](#checklists). Pass each open issue that must close first with `--blocked-by <n>`, and the parent with `--parent <n>`.
    - If an existing issue depends on a new one, add the blocker to it after filing, with the `gh api` command in [Issues](#issues), as [Drafts and writes](#drafts-and-writes) describes.
    - Run the [Before presenting an issue](#checklists) checklist for each issue.
    - After the last answer, save each body in a file outside the repository. File each blocker and each parent before the issues that depend on it, with one `bot-sessions issue` per issue. Pass the numbers that earlier commands printed with `--blocked-by` and `--parent`.
    - Show each issue's draft as [Who does what](#who-does-what) describes, and run its `bot-sessions issue` without waiting for a reply.
    - The session ends after it files the last issue in its set.
        - For each new issue that [Choosing the next issue](#checklists) would pick, show and run the command that opens its plan session, as [Draft, plan, build, review](#draft-plan-build-review) describes. The command names the main worktree's full path, as the plan step defines it, such as `bot-sessions -C C:\projects\app plan 126`.
        - For each new issue with an open blocker, follow its blockers, and their blockers, until each path reaches an open issue that [Choosing the next issue](#checklists) would pick, or one that `bot-sessions status` lists as building. Show and run the plan command for each issue that [Choosing the next issue](#checklists) would pick, with the main worktree's full path.
        - A building issue ends its path without a plan command. Its build session already runs.
        - Then show and run one `bot-sessions -C <main worktree> queue N...` command. It names each new issue with an open blocker, and each open blocked issue on the paths to its blockers, such as `bot-sessions -C C:\projects\app queue 127 128`. The queue runs each issue's next step after its blockers and sub-issues close.
        - A new issue without open blockers stays off the queue.
        - Don't plan the issues.
3. The plan step is a new session, started with `plan N`. It only plans.
    - Read #N's body, comments, parent, sub-issues and blockers, as [Outside authors](#outside-authors) describes. Read the repository's rules.
    - If `plans/N.md` already exists, compare it with #N as it is now, and revise `plans/N.json`.
    - A plan session that `restart` opened has a reason in its first prompt. It revises `plans/N.json` for that reason. After `restart --fresh`, `plans/N.md` and `plans/N.json` are gone, and the session writes a new plan.
    - If [Choosing the next issue](#checklists) would skip #N, name the dependency. If the dependency isn't recorded as a blocker, show the blocker's draft and add it, as [Drafts and writes](#drafts-and-writes) describes. Then stop.
    - If an answer would change the plan, ask and wait.
    - Write the plan as a form in `plans/N.json` in the main worktree: the first folder that `git worktree list` prints, or in a bare repository the worktree on the default branch. A session in a linked worktree writes it there too. `bot-sessions render-plan -h` shows the form's fields.
    - Each time you write the form, run `bot-sessions render-plan N`. It writes `plans/N.draft.md` and prints the plan. Show its output in chat as printed. Don't use the tool's plan mode.
    - When `render-plan` names a field, fix that field in `plans/N.json` and run `render-plan` again.
    - The plan refers to #N. It never rewrites #N.
    - Change nothing in the repository. Don't create a worktree, branch or commit, and don't edit code or docs. In the repository, `plans/N.json` is the only file that the session writes. Only `render-plan` writes `plans/N.draft.md`. A plan session never writes `plans/N.md`.
    - Send a new issue to `bot-sessions draft`, as [Incidental findings](#incidental-findings) describes. Run each other GitHub change, such as an edit to another issue, as [Drafts and writes](#drafts-and-writes) describes. Don't create a new label.
    - End each plan you show with one command in a fenced code block, never in prose, and run it, as [Draft, plan, build, review](#draft-plan-build-review) describes. The command approves the plan and opens the build session. It names the main worktree's full path with `-C`, such as:

        ```
        bot-sessions -C C:\projects\app build 60
        ```

    - `bot-sessions approve N` and `bot-sessions build N` are the only ways to approve a plan. When the maintainer replies "approved" or similar, show the command in a fenced code block again and run it. Don't save the plan. See [Implementation plans](#implementation-plans).
4. The build step is a new session, started with `build N`.
    - Read `plans/N.md` in the main worktree and #N, as [Outside authors](#outside-authors) describes. If the plan file is missing, say so and stop. Don't plan in the build session.
    - Follow [Branch, commit, review, merge](#branch-commit-review-merge).
    - If the plan is wrong in a way that changes scope, ask the maintainer with a question that keeps the turn going. After a yes, show `bot-sessions -C <main worktree> restart N --mode plan --reason "<what is wrong>"` in a fenced code block and run it. Don't re-plan.
5. The review step is a new session, started with `review N`. Follow [Branch review](#branch-review).

### Branch, commit, review, merge

1. Branch from `{upstreamRemote}/{baseBranch}` as `<type>/<short-name>`, e.g. `feat/csv-export`. Each issue gets one branch. Never commit or stash on `{baseBranch}`. The only commits on `{baseBranch}` are squash merges.
2. Commit each logical unit as you go. Reference the issue.
3. roborev reviews each commit. Handle each review when it finishes (`roborev show --job <id>`). Fix findings in a new commit. Then run `roborev comment` and `roborev close`.
    - After the first commit, start one background monitor. It polls `roborev list` every 15 seconds and prints a line for each finished review. Handle each one when it arrives. Run one monitor only. Restart it when it expires, until the last review is closed.
    - While a review is running or unhandled, keep the turn going. Wait with `roborev wait --job <id>` and handle the result. Send the maintainer one message, after the last review on the branch is closed. The rule covers every message, including a hand-over, a summary, a status line, and a request to push, tag or run a command. A question about an open finding or a denied prompt is exempt. Ask it with a question that keeps the turn going, such as Claude Code's `AskUserQuestion` tool. In a build session that bot-sessions opened, a Stop hook enforces the rule.
    - Before `bot-sessions submit N`, run `roborev list --open`. Resolve or close everything on the branch.
    - A finding is only a suggestion. Fix real bugs, missing behavior tests and misleading user-facing output. Decline the rest with a one-line reason, especially fixes that:
        - test implementation details, such as internal flags or mocked helpers,
        - duplicate the formatter, the linter or an upstream library,
        - add cases for inputs that users never write,
        - harden one function for the third time.
    - If unsure, ask the maintainer. Don't add code.
4. After the last commit review is closed, submit the PR:
    - Run the [Before opening a PR](#checklists) checklist.
    - Write the PR's final title and body from [Pull requests](#pull-requests). Save them in `plans/N.pr.md` in the main worktree: the title on the first line, a blank line, then the body.
    - Show the draft in chat with the items that [Who does what](#who-does-what) lists, with the base branch `{baseBranch}`.
    - Show and run the command that pushes the branch and opens the PR, as [Draft, plan, build, review](#draft-plan-build-review) describes, such as `bot-sessions -C C:\projects\app submit 60`, with the main worktree's full path.
    - Then show and run the command that reviews the branch, such as `bot-sessions -C C:\projects\app review 60`, with the main worktree's full path.
5. Review with roborev and by hand. [Who does what](#who-does-what) names who merges the PR. The issue closes itself.

The branch types are `feat`, `fix`, `docs`, `refactor`, `perf`, `style`, `test`, `ci` and `chore`. Labels match the types, except that `fix` uses the `bug` label.
