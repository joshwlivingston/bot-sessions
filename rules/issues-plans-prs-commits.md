## Issues, plans, PRs and commits

An issue, a plan, a PR and a commit each have one job. Don't copy content from one to another.

Leave out AI attribution everywhere. Don't add "Generated with Claude Code" lines, links or emoji to issues, PRs or comments. Don't put an AI identity in commits, such as a `Co-Authored-By: Claude` trailer. Don't add a `Claude-Session:` line or a `claude.ai/code/session_` link. This rule overrides tool defaults. Human co-authors may get `Co-authored-by` lines.

| | Issue | Plan | PR | Commit |
|---|---|---|---|---|
| Answers | What and why | How | What was built | What this unit changes |
| Written | Before the work | After the issue, before code | Once, with its final title and body | During the work |
| Lives in | GitHub issue | `plans/N.md`, kept off GitHub | GitHub PR | Git history |
| Contains | Problem; desired outcome; acceptance criteria; open questions about implementation | Branch; files and functions; approach; steps; verification | What changed; deviations from the issue, never from the plan; `Closes #N` | One-line conventional subject; body only if the reason isn't obvious; `Fixes #N` on its own line |
| Excludes | Approach or steps | The issue's problem; the PR's title and body | The issue's problem, linked instead; the plan's steps | Prose for the PR |

### Issues

- The title is a plain description, without a type or label. After [approval](#who-does-what), run `bot-sessions issue create --repo {upstreamRepo} --title "..." --label <label> --body-file <path>`.
- The body has three level-2 headings, in this order: `## Problem`, `## Desired outcome` and `## Acceptance criteria`. It has no other headings.
- `## Problem` states the problem. `## Desired outcome` states the desired outcome. `## Acceptance criteria` lists the criteria as checkable items.
- Open questions in the body are only questions about implementation, such as which files, functions or libraries the change uses. The [plan step](#draft-plan-build-review) answers them. A question about behavior or product asks what a program does or prints, or which commands and flags it accepts. Only the maintainer can answer it, and the [draft step](#draft-plan-build-review) asks it before the issue is filed.
- Size the body to the change. An issue as long as its diff is too long.
- Record each open issue that must close first as a blocker. Pass each blocker to `bot-sessions issue create` with `--blocked-by <n>`, and the parent with `--parent <n>`. To add a blocker to an issue that already exists, run `gh api --method POST "repos/{upstreamRepo}/issues/<n>/dependencies/blocked_by" -F issue_id=<id>` as [Drafts and writes](#drafts-and-writes) describes, where `<id>` comes from `gh api "repos/{upstreamRepo}/issues/<blocker>" --jq .id`. Don't write a dependency only in the body.

### Implementation plans

- Write the plan after the issue, in its own session. Reference the issue number. Don't restate the issue.
- `bot-sessions build N` or `bot-sessions continue N` saves the approved draft as `plans/N.md` in the main worktree. `plans/` is gitignored. The build session looks only there.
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
- Measure deviations against the issue, never the plan. Each names the criterion, what differs and why.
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
