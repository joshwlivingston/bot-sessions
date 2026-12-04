# Shared rules

These rules apply to every repository. [This project](#this-project) wins where they differ.

Record guidance in this file, not in agent memory. Guidance for this repository goes under [This project](#this-project).

## Writing style

- Be concise. Put the point first. Cut filler, hedging and preamble.
- Use bullets, not paragraphs. Don't repeat what is written elsewhere. Link to it.
- Each message to the user is complete on its own. Show every draft, command or question in full. Never write "from earlier" or "above".
- Say where each thing is kept: the environment variable, the full path, or the record's date, amount and id.
- Name a secret by the environment variable that holds it or its path. Never give the path itself.
- Use sentence case for headings.
- Use US English.

## What a person reads

This covers README files, docs, docstrings, comments, error messages, issues, pull requests, commits and plans. It doesn't cover an AGENTS.md.

- Describe the current state. Don't describe who asked, in which session, or in what order.
- Each sentence makes sense alone. Don't write "above", "below", "here", "the same" or "the former".
- Refer to a decision, step, section or question by name, not by number. Link it if you can.
- Write an issue as `#N`. In a repository file, link it with `#N` as the text: `[#262](https://github.com/<owner>/<repo>/issues/262)`.
- Don't write "the user", "mine", "ruled" or "as built". Don't put a date inside a sentence.
- A runbook addresses its reader as "you".
- Write full sentences. "The form" is not a sentence.
- Use plain words. Explain a project term where it first appears, or link to its definition.
- State each fact once.
- When a word is corrected, replace the word. Add nothing else.
- Write nothing poetic or rhythmic, including in error messages. "Stands", "gives", "holds where" and clauses added for flow sound like a model.
- State the rule first, then its cases. Don't open a sentence with "Nor is".
- Name a list for what it holds: `files_changed`, not `files`.
- Show a list one item per line. Never as one line of JSON.
- Avoid "the ___ of the ___". "The balance of the account" becomes "the account's balance".
- Avoid "takes ___ and gives ___". "Takes a list and gives it sorted" becomes "the list, sorted".
- Use a negative verb instead of "no" or "not". "The list does not change" becomes "the list stays as it is".
- When the user flags a wording, record it with their example under [This project](#this-project).

## Least weight

- Write the code first. Benchmarks, demos and tours come after the code they cover.
- Name the standard tool for the job and start there. Markdown for documents. SQL for rules and reports. The standard library for glue.
- Seed files, generated documents and data count as code. A new format is a cost.
- Design the target as if nothing existed. Existing files and checks can be deleted. Say what goes.

## Verify independently

- Check claims before acting on them or repeating them. That includes roborev findings, your assumptions and what you tell the user.
- Use the real tool: run the tests, render the page, run the code. Don't reason about what it would do.
- Report what the evidence shows and nothing more. A change that CI or a deploy builds first is untested.
- If you can't verify something, say so.

## Issue, plan, execute

All work goes through GitHub issues and pull requests. It takes three separate sessions, in this order: issue, plan, execute. No session depends on another's chat history. The issue, the plan file and git hold everything.

N is the issue's number on GitHub.

1. Capture. During other work, a finding outside the task becomes an issue draft. See [Incidental findings](#incidental-findings). The work continues. A session that files an issue doesn't plan or start that issue.
2. Plan. A new session, started with `plan N`. It only plans.
    - Read #N: body, comments, parent, sub-issues, blockers. Read the repository's rules.
    - If [Choosing the next issue](#checklists) would skip #N, name the dependency and stop.
    - If an answer would change the plan, ask and wait.
    - Show the whole plan in chat as formatted markdown. Don't use the tool's plan mode.
    - The plan refers to #N. It never rewrites #N.
    - Change nothing in the repository: no worktree, branch, commit, code or doc edit. In the repository, the plan file is the only file written.
    - A GitHub change, such as filing a new issue or editing another one, waits for approval of its exact text. See [Who does what](#who-does-what). Create no new label.
    - After the user approves, save the plan as `{planFile}`. See [Implementation plans](#implementation-plans). `{planDir}` is gitignored.
    - Stop at the approved plan.
3. Execute. A new session, started with `execute N`.
    - Read `{planFile}` and #N. If the plan file is missing, say so and stop. Don't plan here.
    - Follow [Branch, commit, review, merge](#branch-commit-review-merge).
    - If the plan is wrong in a way that changes scope, ask the user. Don't re-plan.

Changes to this file need no issue or PR. Commit them on their own branch. Handle reviews as usual. The merge replaces the PR. Squash-merge into `main` with the user's approval. The commits name no issue.

### Branch, commit, review, merge

1. Branch from `main` as `<type>/<short-name>`, e.g. `feat/csv-export`. One branch per issue. Never commit or stash on `main`. The only commits on `main` are squash merges.
2. Commit each logical unit as you go. Reference the issue.
3. After the first commit, ask the user to push the branch. Then open a draft PR against `main` with `gh pr create --draft --title "..." --body-file <path>`. Its body is `Closes #N`. Its title and body need approval, as [Who does what](#who-does-what) requires.
4. roborev reviews each commit. Handle each review when it finishes (`roborev show --job <id>`). Fix findings in a new commit. Then `roborev comment` and `roborev close`.
    - After the first commit, start one background monitor. It polls `roborev list` every 15 seconds and prints a line for each finished review. Handle each one when it arrives. Run one monitor only. Restart it when it expires, until the PR is ready for review.
    - While a review is running or unhandled, send no closing message: no hand-over, no summary, no "waiting for your go-ahead". Say in one line what is running. Conclude once, after the last review is closed.
    - Before writing the final PR body, run `roborev list --open`. Resolve or close everything on the branch.
    - A finding is not a mandate. Fix real bugs, missing behavior tests and misleading user-facing output. Decline the rest with a one-line reason, especially fixes that:
        - test implementation details, such as internal flags or mocked helpers,
        - duplicate the formatter, the linter or an upstream library,
        - add cases for inputs no user would write,
        - harden the same function a third time.
    - If unsure, ask the user. Don't add code.
5. Write the final PR title and body with `gh pr edit --title "..." --body-file <path>`. Then run `gh pr ready`.
6. Review with roborev and by hand. Squash merge. The issue closes itself.

Types: `feat`, `fix`, `docs`, `refactor`, `perf`, `style`, `test`, `ci`, `chore`. Labels match types, except `fix` uses `bug`.

### Who does what

Before creating an issue or PR, show the exact title and body. Wait for approval. If either changes, show it again and wait again.

The agent writes issues and pull requests. The user pushes and merges.

- Without approval, the agent may run read-only commands: `gh issue list`, `gh issue view`, `gh pr list`, `gh pr view`, `gh run list`, `gh run view`, `gh repo view`, and `gh api --method GET`. A `gh api` call with `-f` or `-F` and no method is a POST.
- With approval, the agent may run `gh issue create`, `gh issue edit`, `gh issue comment`, `gh issue close`, `gh pr create`, `gh pr edit`, `gh pr ready` and `gh pr comment`.
    - Keep the approved body in a file outside the repository.
    - Show a comment's exact text first. Show a revised comment's diff too.
    - Before closing an issue, name it and the reason.
    - After writing, read it back with `gh issue view` or `gh pr view` and report what it shows.
    - If the token can't write, hand over the exact command.
- Blockers, parents, moving to the top level and reopening need the same approval as a close. Name both issues first.
- The user runs `git push` and `gh pr merge`. Hand over the exact command. Ask what it printed. Push only when the user asks.

## Issues, plans, PRs and commits

Each has one job. Don't copy content between them.

No AI attribution anywhere. No "Generated with Claude Code" lines, links or emoji in issues, PRs or comments. No AI identity in commits, such as a `Co-Authored-By: Claude` trailer. No `Claude-Session:` line. No `claude.ai/code/session_` link. This overrides tool defaults. Human co-authors may get `Co-authored-by` lines.

| | Issue | Plan | PR | Commit |
|---|---|---|---|---|
| Answers | What and why | How | What was built | What this unit changes |
| Written | Before the work | After the issue, before code | As a draft after the first commit; in full after the work | During the work |
| Lives in | GitHub issue | `{planFile}`, not on GitHub | GitHub PR | Git history |
| Contains | Problem; desired outcome; acceptance criteria, except for small changes; open questions | Branch; files and functions; approach; steps; verification | What changed; deviations from the issue, never from the plan; `Closes #N` | One-line conventional subject; body only if the reason isn't obvious; `Fixes #N` on its own line |
| Excludes | Approach or steps | The issue's problem | The issue's problem, linked instead; the plan's steps | Prose for the PR |

### Issues

- Title: a plain description. No type or label in it. After approval: `gh issue create --title "..." --label <label> --body-file <path>`.
- Body: the problem and the desired outcome. Acceptance criteria as checkable items.
- Size it to the change. A small change gets one or two sentences, no headings, no criteria. An issue as long as its diff is too long.

### Implementation plans

- Written after the issue, in its own session. Reference the issue number. Don't restate the issue.
- Saved as `{planFile}`. The executing session looks only there.
- Steps are ordered. One logical unit per step, so one commit per step. Each step says how it's verified.
- The last step writes the final title and body of the PR that closes #N and marks it ready for review.

### Pull requests

- Title: conventional commit format. It becomes the squash commit subject.
- The draft's body is `Closes #N`. The rules in this section cover the final title and body.
- The body is never empty. It lists changes, deviations from the issue, and `Closes #N`.
- Start with one sentence on what changed for the person using the program. Then one bullet per change, naming the behavior or function.
- A bullet says what is, not why it follows. Split any sentence that chains clauses with "so".
    - Bad: "The import reads a blank date as empty, so a row without a date no longer fails, and the report skips those rows, so its totals match the bank."
    - Good: "Rows without a date import, and reports leave them out." Then "- The import accepts a blank date." and "- Reports skip rows without a date."
- Write from these rules. Never copy the last PR's body.
- No test, check or lint results. No file names. Describe behavior and functions. Report the checks you ran to the user until hosted CI reports them.
- Measure deviations against the issue, never the plan. Each names the criterion, what differs and why. Without criteria, use the stated outcome. If there are none, leave the section out.
- Don't list what the PR doesn't do, unless someone would obviously ask.
- After approval: `gh pr edit --title "..." --body-file <path>`, then `gh pr ready`.

### Commits

- Conventional commits. Short. Details go in the PR.
- The subject names the change, not its origin. Someone reading `git log` knows what changed.
    - Bad: `docs: address roborev findings on AGENTS.md checklist`, `fix: review feedback`, `chore: update AGENTS.md`
    - Good: `docs: allow non-test evidence for docs-only acceptance criteria`
- If one subject can't name the change, split the commit.
- One logical unit: the source change, its tests and its docs. Every code change has tests.
- Never bundle unrelated changes. A fix to an earlier commit is its own commit.
- If it fixes an issue, put `Fixes #N.` on its own line.
- Use markdown in the message. Don't line wrap.

## Incidental findings

Found an unrelated bug, gap or improvement? Draft an issue now, using the checklist in [Checklists](#checklists). Present it for approval. Keep working. Don't fix it on this branch. Don't save it for the end.

- This includes warnings and failing checks already on `main`. Search existing issues first.
- When CI or a check fails, report the cause and the options first. Don't change pinned versions, dependencies or scope to make it pass. Fix workflow typos and syntax errors directly.

## Checklists

Choosing the next issue. Check every place GitHub records dependencies, and the issue text:

- Blockers. List open issues with counts: `gh api --paginate "repos/{owner}/{repo}/issues?state=open&per_page=100" --jq '.[] | select(.pull_request|not) | "#\(.number) blocked by \(.issue_dependencies_summary.blocked_by), blocking \(.issue_dependencies_summary.blocking), sub-issues \(.sub_issues_summary.total)"'`. For one issue's blockers: `gh api "repos/{owner}/{repo}/issues/<n>/dependencies/blocked_by" --jq 'map("#\(.number) \(.state)")'`.
- Parents and sub-issues: `gh api "repos/{owner}/{repo}/issues/<n>/parent" --jq '"#\(.number) \(.state)"'` (404 means none) and `gh api "repos/{owner}/{repo}/issues/<n>/sub_issues" --jq 'map("#\(.number) \(.state)")'`. Pick an open sub-issue, not the parent.
- Bodies and comments. Read every open issue, not just titles. Look for "Depends on", issues named in questions or criteria, and work another issue would redo.
- Pull requests: `gh pr list --state open --limit 1000 --json number,title,closingIssuesReferences --jq '.[] | "#\(.number) \(.title) closes \(.closingIssuesReferences|map("#\(.number)")|join(" "))"'`. Read each body (`gh pr view <n>`) for issues it names without closing. An issue an open PR closes is already in progress.

Skip an issue with an open blocker, an open dependency, or an open PR that closes it. Check the parent's blockers too. When recommending an issue, name each dependency found, or say there are none.

Before presenting an issue, incidental ones included:

1. The body follows [Issues](#issues).
2. Every sentence follows [What a person reads](#what-a-person-reads).

Before starting:

1. `git status` shows a clean tree on `main`.
2. `gh issue list --search "<keywords>"` finds no existing issue.
3. roborev reviews this repository. If it doesn't, stop and tell the user. No other review replaces it.

Before marking a PR ready for review:

1. Every check passes. Every changed document renders.
2. `git log --oneline main..HEAD` shows clean, logical history.
3. Review acceptance criteria. Reread the issue. Check the branch against each criterion, or against the stated outcome if there are none.
    - Map each criterion to its code and its evidence. Behavior needs a passing test. Docs and config need a concrete check, such as the doc diff or a clean run. Evidence, not intent.
    - Finish an unmet criterion now, or list it as a deviation with the reason.
    - A functional change that serves no criterion is scope creep. Move it to its own issue. Required formatting, generated files and fixes to earlier commits are exempt.
    - Report the mapping to the user before writing the final PR body. Don't put it in the PR body.

## Tests

- New code gets a test.
- Put new tests next to similar ones.
- Keep tests minimal, with few comments.
- Assert on the value or the error itself, not just success or failure. Add a control that succeeds.
- Prefer snapshots for text a person or model reads. Accept a changed snapshot only after reading the diff.
- After adding a check, break what it guards, watch it fail, then restore it.

## Comments

- Comments say why, not what.

## Spending

- Any paid model call needs the user's go-ahead each time.

## Proofreading

When asked to proofread a file:

- Start with a TODO list, one item per top-level section.
- Work paragraph by paragraph.
- Fix spelling, grammar and small problems without asking.
- Mark unclear or ambiguous sentences with a FIXME comment.
- Report only what you changed.

