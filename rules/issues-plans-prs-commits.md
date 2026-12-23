## Issues, plans, PRs and commits

An issue, a plan, a PR and a commit each have one job. Don't copy content from one to another.

Leave out AI attribution everywhere. Don't add "Generated with Claude Code" lines, links or emoji to issues, PRs or comments. Don't put an AI identity in commits, such as a `Co-Authored-By: Claude` trailer. Don't add a `Claude-Session:` line or a `claude.ai/code/session_` link. This rule overrides tool defaults. Human co-authors may get `Co-authored-by` lines.

| | Issue | Plan | PR | Commit |
|---|---|---|---|---|
| Answers | What and why | How | What was built | What this unit changes |
| Written | Before the work | After the issue, before code | Once, with its final title and body | During the work |
| Lives in | GitHub issue | `plans/N.md`, kept off GitHub | GitHub PR | Git history |
| Contains | Problem; desired outcome; acceptance criteria | Branch; ordered steps, each with implementation bullets and verification bullets | What changed; deviations from the issue, never from the plan; `Closes #N` | One-line conventional subject; body only if the reason isn't obvious; `Fixes #N` on its own line |
| Excludes | Approach or steps | The issue's problem; the PR's title and body | The issue's problem, linked instead; the plan's steps | Prose for the PR |

### Issues

- The title is a plain description, without a type or label. After [approval](#who-does-what), run `bot-sessions issue --repo {upstreamRepo} --title "..." --label <label> --body-file <path>` with the [run tool](#the-run-tool).
- The body has three level-2 headings, in this order: `## Problem`, `## Desired outcome` and `## Acceptance criteria`. It has no other headings.
- `## Problem` states the problem. `## Desired outcome` states the desired outcome. `## Acceptance criteria` lists the criteria as checkable items.
- The body leaves out questions. The [plan step](#draft-plan-build-review) answers each question about implementation, such as which files, functions or libraries the change uses. A question about behavior or product asks what a program does or prints, or which commands and flags it accepts. Only the maintainer can answer it, and the [draft step](#draft-plan-build-review) asks it before the issue is filed.
- Size the body to the change. An issue as long as its diff is too long.
- Record each open issue that must close first as a blocker. Two issues that change the same code or layout close one after the other. When either order works, record the older issue as the newer one's blocker. Pass each blocker to `bot-sessions issue` with `--blocked-by <n>`, and the parent with `--parent <n>`. To add a blocker to an issue that already exists, run `bot-sessions gh api --method POST "repos/{upstreamRepo}/issues/<n>/dependencies/blocked_by" -F issue_id=<id>` with the [run tool](#the-run-tool), as [Drafts and writes](#drafts-and-writes) describes, where `<id>` comes from `gh api "repos/{upstreamRepo}/issues/<blocker>" --jq .id`. Don't write a dependency only in the body.

### Implementation plans

- Write the plan after the issue, in its own session. Reference the issue number. Don't restate the issue.
- `bot-sessions build N` or `bot-sessions N` saves the approved draft as `plans/N.md` in the main worktree. `plans/` is gitignored. The build session looks only there.
- Order the steps. Each step is one logical unit and gets one commit. Each step says how it's verified.

### Pull requests

- The title uses conventional commit format. It becomes the squash commit subject.
- The body always lists changes, deviations from the issue, and `Closes #N`.
- Start with one sentence on what changed for the person using the program. Then write one bullet per change, naming the behavior or function.
- A bullet says what is and leaves out why it follows. Split any sentence that chains clauses with "so".
    - Bad: "The import reads a blank date as empty, so a row without a date no longer fails, and the report skips those rows, so its totals match the bank."
    - Good: "Rows without a date import, and reports leave them out." Then "- The import accepts a blank date." and "- Reports skip rows without a date."
- Write from these rules. Never copy the last PR's body.
- Leave out test, check and lint results, and file names. Describe behavior and functions. Report the checks you ran to the maintainer until hosted CI reports them.
- Measure deviations against the issue, never the plan. Each names the criterion or the change outside the criteria, what differs and why.
- Don't list what the PR doesn't do, unless someone would obviously ask.

### Commits

- Write short conventional commits. Details go in the PR.
- The subject names the change instead of its origin. Someone reading `git log` knows what changed.
    - Bad: `docs: address roborev findings on AGENTS.md checklist`, `fix: review feedback`, `chore: update AGENTS.md`
    - Good: `docs: allow non-test evidence for docs-only acceptance criteria`
- If one subject can't name the change, split the commit.
- A commit holds one logical unit: the source change, its tests and its docs. Every code change has tests.
- Never bundle unrelated changes. A fix to an earlier commit is its own commit.
- If it fixes an issue, put `Fixes #N.` on its own line.
- Use markdown in the message. Don't line wrap.

### Branch, commit, review, merge

1. Branch from `{upstreamRemote}/{baseBranch}` as `<type>/<short-name>`, e.g. `feat/csv-export`. Each issue gets one branch. Never commit or stash on `{baseBranch}`. The only commits on `{baseBranch}` are squash merges.
2. Commit each logical unit as you go. Reference the issue.
3. roborev reviews each commit. Handle each review when it finishes (`roborev show --job <id>`). Fix findings in a new commit. Then run `roborev comment` and `roborev close`.
    - After the first commit, start one background monitor. It polls `roborev list` every 15 seconds and prints a line for each finished review. Handle each one when it arrives. Run one monitor only. Restart it when it expires, until the last review is closed.
    - While a review is running or unhandled, keep the turn going. Wait with `roborev wait --job <id>` and handle the result. Send the maintainer one message, after the last review on the branch is closed. The rule covers every message, including a hand-over, a summary, a status line, and a request to push, tag or run a command. A question about an open finding, a denied prompt or a refused call is exempt. Ask it with a [question that keeps the turn going](#questions-that-keep-the-turn-going). In a build session that bot-sessions opened, a Stop hook enforces the rule. When a review stays queued or running for 10 minutes, the Stop hook lets the turn end with a message that names the job's id and status.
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
    - Show the draft with `bot-sessions show submit N`, as [Drafts and writes](#drafts-and-writes) describes.
    - Show the command that pushes the branch and opens the PR, and run it with the [run tool](#the-run-tool), as [Draft, plan, build, review](#draft-plan-build-review) describes, such as `bot-sessions -C C:\projects\app submit 60`, with the main worktree's full path.
    - Then show the command that reviews the branch, and run it with the run tool, such as `bot-sessions -C C:\projects\app review 60`, with the main worktree's full path.
5. Review with roborev and by hand. [Who does what](#who-does-what) names who merges the PR. The issue closes itself.

The branch types are `feat`, `fix`, `docs`, `refactor`, `perf`, `style`, `test`, `ci` and `chore`. Labels match the types, except that `fix` uses the `bug` label.
