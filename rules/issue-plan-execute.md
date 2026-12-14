## Issue, plan, execute

All work goes through GitHub issues and pull requests. It takes four separate sessions, in this order: draft, plan, execute, review. Each session works without another session's chat history. The issue, the plan file and git hold everything.

N is the issue's number on GitHub.

1. The capture step happens during other work. A finding outside the task goes to `bot-sessions issue draft`, which opens a new session that drafts the issue and files it after [approval](#who-does-what). See [Incidental findings](#incidental-findings). The work continues. A session that files an issue doesn't plan or start that issue.
2. The draft step is a new session, started with `draft an issue`. The text after `Message:` is the finding. The session drafts and files one issue.
    - Search existing issues for one that covers the message, as [Before presenting an issue](#checklists) describes. If one covers it, name it and stop.
    - Write the title, label and body as [Issues](#issues) describes.
    - Ask the maintainer each question about [behavior or product](#issues) with a question that keeps the turn going, such as Claude Code's `AskUserQuestion` tool. Ask before showing the draft. Write each answer into the desired outcome or the acceptance criteria.
    - Check dependencies with each item under [Choosing the next issue](#checklists). Pass each open issue that must close first with `--blocked-by <n>`, and the parent with `--parent <n>`.
    - If an existing issue depends on the new one, add the blocker to it after filing, with the `gh api` command in [Issues](#issues).
    - Run the [Before presenting an issue](#checklists) checklist.
    - After the last answer, save the body in a file outside the repository. Show the draft as [Who does what](#who-does-what) describes, and run `bot-sessions issue create` in the same turn.
    - After filing, end with the command that plans the issue, such as `cd C:\projects\app && bot-sessions start 126`, with the main worktree's full path, as the plan step defines it. Don't plan or start the issue.
3. The plan step is a new session, started with `plan N`. It only plans.
    - Read #N's body, comments, parent, sub-issues and blockers. Read the repository's rules.
    - If `plans/N.md` already exists, compare it with #N as it is now, and revise it.
    - If [Choosing the next issue](#checklists) would skip #N, name the dependency. If the dependency isn't recorded as a blocker, show the blocker to add and wait for [approval](#who-does-what). Then stop.
    - If an answer would change the plan, ask and wait.
    - Show the whole plan in chat as formatted markdown. Don't use the tool's plan mode.
    - Each time you show a plan, write it to `plans/N.draft.md` in the main worktree: the first folder that `git worktree list` prints, or in a bare repository the worktree on the default branch. A session in a linked worktree writes it there too.
    - The plan refers to #N. It never rewrites #N.
    - Change nothing in the repository. Don't create a worktree, branch or commit, and don't edit code or docs. In the repository, `plans/N.draft.md` is the only file written. A plan session never writes `plans/N.md`.
    - A GitHub change, such as filing a new issue or editing another one, waits for [approval](#who-does-what) of its exact text. Don't create a new label.
    - End each plan you show with one command in a fenced code block, never in prose. The command approves the plan and opens the execute session. It names the main worktree's full path with `-C`, such as:

        ```
        bot-sessions -C C:\projects\app approve 60 && bot-sessions -C C:\projects\app continue 60
        ```

    - `bot-sessions approve N` is the only way to approve a plan. When the maintainer replies "approved" or similar, answer with the command in a fenced code block. Don't save the plan. See [Implementation plans](#implementation-plans).
4. The execute step is a new session, started with `execute N`.
    - Read `plans/N.md` in the main worktree and #N. If the plan file is missing, say so and stop. Don't plan in the execute session.
    - Follow [Branch, commit, review, merge](#branch-commit-review-merge).
    - If the plan is wrong in a way that changes scope, ask the maintainer. Don't re-plan.
5. The review step is a new session, started with `review N`. Follow [Branch review](#branch-review).

### Branch, commit, review, merge

1. Branch from `{upstreamRemote}/{baseBranch}` as `<type>/<short-name>`, e.g. `feat/csv-export`. Each issue gets one branch. Never commit or stash on `{baseBranch}`. The only commits on `{baseBranch}` are squash merges.
2. Commit each logical unit as you go. Reference the issue.
3. roborev reviews each commit. Handle each review when it finishes (`roborev show --job <id>`). Fix findings in a new commit. Then run `roborev comment` and `roborev close`.
    - After the first commit, start one background monitor. It polls `roborev list` every 15 seconds and prints a line for each finished review. Handle each one when it arrives. Run one monitor only. Restart it when it expires, until the last review is closed.
    - While a review is running or unhandled, keep the turn going. Wait with `roborev wait --job <id>` and handle the result. Send the maintainer one message, after the last review on the branch is closed. The rule covers every message, including a hand-over, a summary, a status line, and a request to push, tag or run a command. A question about an open finding or a denied prompt is exempt. Ask it with a question that keeps the turn going, such as Claude Code's `AskUserQuestion` tool. In an execute session that `bot-sessions start` opened, a Stop hook enforces the rule.
    - Before ending with `bot-sessions review N`, run `roborev list --open`. Resolve or close everything on the branch.
    - A finding is only a suggestion. Fix real bugs, missing behavior tests and misleading user-facing output. Decline the rest with a one-line reason, especially fixes that:
        - test implementation details, such as internal flags or mocked helpers,
        - duplicate the formatter, the linter or an upstream library,
        - add cases for inputs that users never write,
        - harden one function for the third time.
    - If unsure, ask the maintainer. Don't add code.
4. After the last review is closed, end with the command that reviews the branch, such as `cd C:\projects\app && bot-sessions review 60`, with the main worktree's full path. The review session pushes and opens the PR.
5. Review with roborev and by hand. Squash-merge the PR. The issue closes itself.

The branch types are `feat`, `fix`, `docs`, `refactor`, `perf`, `style`, `test`, `ci` and `chore`. Labels match the types, except that `fix` uses the `bug` label.
