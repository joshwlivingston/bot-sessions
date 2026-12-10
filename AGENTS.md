<!-- bot-sessions:begin version=v0.2.0-alpha -->
# Shared rules

These rules apply to every repository. [This project](#this-project) wins where they differ.

The maintainer is the person who directs the agent and approves its work.

Record guidance in this file instead of agent memory. Guidance for this repository goes under [This project](#this-project).

## Writing style

- Be concise. Put the point first. Cut filler, hedging and preamble.
- Use bullets instead of paragraphs. Don't repeat what is written elsewhere. Link to it.
- Each message to the maintainer is complete on its own. Show every draft, command or question in full. Never write "from earlier" or "above".
- Say where each thing is kept: the environment variable, the full path, or the record's date, amount and id.
- Name a secret by the environment variable that holds it or its path. Never give the path itself.
- Use sentence case for headings.
- Use US English.

## What a person reads

This covers README files, docs, docstrings, comments, error messages, issues, pull requests, commits, plans and AGENTS.md files.

- Describe the current state. Don't describe who asked, in which session, or in what order.
- Each sentence makes sense alone. Don't write "above", "below", "here", "the same" or "the former".
- Refer to a decision, step, section or question by name instead of by number. Link it if you can.
- Write an issue as `#N`. In a repository file, link it with `#N` as the text: `[#262](https://github.com/<owner>/<repo>/issues/262)`.
- Don't write "the user", "mine", "ruled" or "as built". Don't put a date inside a sentence.
- A runbook addresses its reader as "you".
- Write full sentences. "The form" is a fragment.
- Use plain words. Explain a project term where it first appears, or link to its definition.
- State each fact once.
- When a word is corrected, replace the word. Add nothing else.
- Write nothing poetic or rhythmic, including in error messages. "Stands", "gives", "holds where" and clauses added for flow sound like a model.
- State the rule first, then its cases. Don't open a sentence with "Nor is".
- Name a list for what it holds: `files_changed` instead of `files`.
- Show a list one item per line. Never show it as one line of JSON.
- Avoid "the ___ of the ___". "The balance of the account" becomes "the account's balance".
- Avoid "takes ___ and gives ___". "Takes a list and gives it sorted" becomes "the list, sorted".
- Use a negative verb instead of "no" or "not". "The list does not change" becomes "the list stays as it is".
- When the maintainer flags a wording, record it with their example under [This project](#this-project).

## Least weight

- Write the code first. Benchmarks, demos and tours come after the code they cover.
- Name the standard tool for the job and start there. Use Markdown for documents, SQL for rules and reports, and the standard library for glue.
- Seed files, generated documents and data count as code. A new format is a cost.
- Design the target as if nothing existed. Existing files and checks can be deleted. Say what goes.

## Verify independently

- Check claims before acting on them or repeating them. That includes your assumptions, what you tell the maintainer, and findings from roborev, the tool that reviews each commit.
- Use the real tool: run the tests, render the page, run the code. Don't reason about what it would do.
- Report what the evidence shows and nothing more. A change that CI or a deploy builds first is untested.
- If you can't verify something, say so.

## Issue, plan, execute

All work goes through GitHub issues and pull requests. It takes three separate sessions, in this order: issue, plan, execute. Each session works without another session's chat history. The issue, the plan file and git hold everything.

N is the issue's number on GitHub.

1. The capture step happens during other work. A finding outside the task becomes an issue draft, filed after [approval](#who-does-what). See [Incidental findings](#incidental-findings). The work continues. A session that files an issue doesn't plan or start that issue.
2. The plan step is a new session, started with `plan N`. It only plans.
    - Read #N's body, comments, parent, sub-issues and blockers. Read the repository's rules.
    - If [Choosing the next issue](#checklists) would skip #N, name the dependency. If the dependency isn't recorded as a blocker, show the blocker to add and wait for [approval](#who-does-what). Then stop.
    - If an answer would change the plan, ask and wait.
    - Show the whole plan in chat as formatted markdown. Don't use the tool's plan mode.
    - The plan refers to #N. It never rewrites #N.
    - Change nothing in the repository. Don't create a worktree, branch or commit, and don't edit code or docs. In the repository, the plan file is the only file written.
    - A GitHub change, such as filing a new issue or editing another one, waits for [approval](#who-does-what) of its exact text. Don't create a new label.
    - After the maintainer approves, save the plan as `plans/N.md` in the main worktree: the first folder that `git worktree list` prints, or in a bare repository the worktree on the default branch. A session in a linked worktree saves it there too. See [Implementation plans](#implementation-plans). `plans/` is gitignored.
    - Stop at the approved plan.
3. The execute step is a new session, started with `execute N`.
    - Read `plans/N.md` in the main worktree and #N. If the plan file is missing, say so and stop. Don't plan in the execute session.
    - Follow [Branch, commit, review, merge](#branch-commit-review-merge).
    - If the plan is wrong in a way that changes scope, ask the maintainer. Don't re-plan.

### Branch, commit, review, merge

1. Branch from `origin/main` as `<type>/<short-name>`, e.g. `feat/csv-export`. Each issue gets one branch. Never commit or stash on `main`. The only commits on `main` are squash merges.
2. Commit each logical unit as you go. Reference the issue.
3. roborev reviews each commit. Handle each review when it finishes (`roborev show --job <id>`). Fix findings in a new commit. Then run `roborev comment` and `roborev close`.
    - After the first commit, start one background monitor. It polls `roborev list` every 15 seconds and prints a line for each finished review. Handle each one when it arrives. Run one monitor only. Restart it when it expires, until the last review is closed.
    - While a review is running or unhandled, keep the turn going. Wait with `roborev wait --job <id>` and handle the result. Send the maintainer one message, after the last review on the branch is closed. The rule covers every message, including a hand-over, a summary, a status line, and a request to push, tag or run a command. A question about an open finding and an incidental issue draft are exempt. Ask them with a question that keeps the turn going, such as Claude Code's `AskUserQuestion` tool. In an execute session that `bot-sessions start` opened, a Stop hook enforces the rule.
    - Before writing the PR body, run `roborev list --open`. Resolve or close everything on the branch.
    - A finding is only a suggestion. Fix real bugs, missing behavior tests and misleading user-facing output. Decline the rest with a one-line reason, especially fixes that:
        - test implementation details, such as internal flags or mocked helpers,
        - duplicate the formatter, the linter or an upstream library,
        - add cases for inputs that users never write,
        - harden one function for the third time.
    - If unsure, ask the maintainer. Don't add code.
4. Ask the maintainer to push the branch. Then open the PR against `main` with `gh pr create --repo joshwlivingston/bot-sessions --base main --title "..." --body-file <path>`, using the final title and body from [Pull requests](#pull-requests). Its title and body need [approval](#who-does-what).
5. Review with roborev and by hand. Squash-merge the PR. The issue closes itself.

The branch types are `feat`, `fix`, `docs`, `refactor`, `perf`, `style`, `test`, `ci` and `chore`. Labels match the types, except that `fix` uses the `bug` label.

### Who does what

Approval is the maintainer's yes to a GitHub write. A write that sends a title or body is approved in chat. The agent shows the draft and ends its turn, and the maintainer replies `approve`. Guard runs the write without a prompt when the maintainer's latest typed message is `approve`, the agent's message right before it shows every value that the write sends, and the write hasn't run since that reply. Guard skips the prompt only for `bot-sessions issue`, `gh issue comment`, `gh issue edit`, `gh pr comment`, `gh pr create` and `gh pr edit`, each with one write per command and without flags that the draft can't show, such as `--fill` or `--reviewer`. Any other reply counts as feedback on the draft.

Every other write raises a Claude Code permission prompt, and the maintainer's yes there is the approval. When `bot-sessions` is on the PATH, the prompt names the action, the repository and the issue or PR number, and shows the title. A `bot-sessions issue` prompt also lists the labels, each blocker and the parent. It shows the body in full unless the body matches a code block that the agent showed in chat before the maintainer's latest typed message. One approval covers one command.

Before a write that sends text, show the repository as `owner/repo`, the issue or PR number as `#N`, the exact title on its own line, each label, blocker and parent, the base branch of a PR, and the exact body in a fenced code block, all in one message. End the turn with that message. Run the command after the maintainer replies `approve`. If anything in the draft changes, show the whole draft again.

Run each GitHub write as a plain `gh` or `bot-sessions issue` command in the Bash or PowerShell tool, so the prompt can show it. Don't write to GitHub from a script.

Every `gh issue` and `gh pr` command names the repository with `--repo joshwlivingston/bot-sessions`, and every `bot-sessions issue` command with `-repo joshwlivingston/bot-sessions`. Every `gh api` path starts with `repos/joshwlivingston/bot-sessions`. Every `git push` names the remote `origin`.

The agent writes issues and pull requests. The maintainer pushes and merges.

- Without approval, the agent may run read-only commands: `gh issue list`, `gh issue view`, `gh pr list`, `gh pr view`, `gh run list`, `gh run view`, `gh repo view`, and `gh api --method GET`. A `gh api` call with `-f` or `-F` and without a method is a POST.
- With approval, the agent may run `bot-sessions issue`, `gh issue edit`, `gh issue comment`, `gh issue close`, `gh pr create`, `gh pr edit` and `gh pr comment`.
    - Keep the approved body in a file outside the repository.
    - Show a comment's exact text first. Show a revised comment's diff too.
    - Before closing an issue, name it and the reason.
    - After writing, read it back with `gh issue view` or `gh pr view` and report what it shows.
    - If the token can't write, hand over the exact command.
- Setting a blocker or a parent, moving an issue to the top level, and reopening an issue each need approval, as a close does. Name both issues first.
- The maintainer runs `git push` and `gh pr merge`. Hand over the exact command. Ask what it printed. Push only when the maintainer asks.
- A handed-over command works from any folder and branch.
    - A git command names the worktree's full path with `-C` and names the branch, e.g. `git -C C:\projects\app\.claude\worktrees\x push -u origin feat/csv-export`.
    - A gh command names the repository with `--repo`, and the PR or issue number when the command acts on one, e.g. `gh pr merge 12 --repo joshwlivingston/bot-sessions --squash`.

## Issues, plans, PRs and commits

Each has one job. Don't copy content between them.

Leave out AI attribution everywhere. Don't add "Generated with Claude Code" lines, links or emoji to issues, PRs or comments. Don't put an AI identity in commits, such as a `Co-Authored-By: Claude` trailer. Don't add a `Claude-Session:` line or a `claude.ai/code/session_` link. This rule overrides tool defaults. Human co-authors may get `Co-authored-by` lines.

| | Issue | Plan | PR | Commit |
|---|---|---|---|---|
| Answers | What and why | How | What was built | What this unit changes |
| Written | Before the work | After the issue, before code | Once, with its final title and body | During the work |
| Lives in | GitHub issue | `plans/N.md`, kept off GitHub | GitHub PR | Git history |
| Contains | Problem; desired outcome; acceptance criteria, unless [exempt](#issues); open questions | Branch; files and functions; approach; steps; verification | What changed; deviations from the issue, never from the plan; `Closes #N` | One-line conventional subject; body only if the reason isn't obvious; `Fixes #N` on its own line |
| Excludes | Approach or steps | The issue's problem | The issue's problem, linked instead; the plan's steps | Prose for the PR |

### Issues

- The title is a plain description, without a type or label. After [approval](#who-does-what), run `bot-sessions issue -repo joshwlivingston/bot-sessions -title "..." -label <label> -body-file <path>`.
- The body states the problem and the desired outcome.
- The body lists acceptance criteria as checkable items. An issue is exempt only when its change leaves every program's behavior and output, and every rule, as they are, such as a fix to a typo, a broken link, a comment or formatting. An exempt issue gets one or two sentences, without headings or criteria.
- Size the body to the change. An issue as long as its diff is too long.
- Record each open issue that must close first as a blocker. Pass each blocker to `bot-sessions issue` with `-blocked-by <n>`, and the parent with `-parent <n>`. To add a blocker to an issue that already exists, after the blocker is [approved](#who-does-what), run `gh api --method POST "repos/joshwlivingston/bot-sessions/issues/<n>/dependencies/blocked_by" -F issue_id=<id>`, where `<id>` comes from `gh api "repos/joshwlivingston/bot-sessions/issues/<blocker>" --jq .id`. Don't write a dependency only in the body.

### Implementation plans

- Write the plan after the issue, in its own session. Reference the issue number. Don't restate the issue.
- Save the plan as `plans/N.md` in the main worktree. The executing session looks only there.
- Order the steps. Each step is one logical unit and gets one commit. Each step says how it's verified.
- The last step opens the PR that closes #N with its final title and body.

### Pull requests

- The title uses conventional commit format. It becomes the squash commit subject.
- The body always lists changes, deviations from the issue, and `Closes #N`.
- Start with one sentence on what changed for the person using the program. Then write one bullet per change, naming the behavior or function.
- A bullet says what is and leaves out why it follows. Split any sentence that chains clauses with "so".
    - Bad: "The import reads a blank date as empty, so a row without a date no longer fails, and the report skips those rows, so its totals match the bank."
    - Good: "Rows without a date import, and reports leave them out." Then "- The import accepts a blank date." and "- Reports skip rows without a date."
- Write from these rules. Never copy the last PR's body.
- Leave out test, check and lint results, and file names. Describe behavior and functions. Report the checks you ran to the maintainer until hosted CI reports them.
- Measure deviations against the issue, never the plan. Each names the criterion, what differs and why. If the issue lacks criteria, use the stated outcome. If it lacks both, leave the section out.
- Don't list what the PR doesn't do, unless someone would obviously ask.
- After [approval](#who-does-what), run `gh pr create --repo joshwlivingston/bot-sessions --base main --title "..." --body-file <path>`.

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

## Incidental findings

Found an unrelated bug, gap or improvement? Draft an issue now, using the checklist in [Checklists](#checklists). Save the draft in a file outside the repository and show it. After [approval](#who-does-what), file it with `bot-sessions issue -repo joshwlivingston/bot-sessions -title "..." -label <label> -body-file <path>`. Keep working. Don't fix it on this branch. Don't save it for the end.

- This includes warnings and failing checks already on `main`. Search existing issues first.
- When CI or a check fails, report the cause and the options first. Don't change pinned versions, dependencies or scope to make it pass. Fix workflow typos and syntax errors directly.

## Checklists

When choosing the next issue, check every place GitHub records dependencies, and the issue text:

- Check blockers. To list open issues with their counts, run `gh api --paginate "repos/joshwlivingston/bot-sessions/issues?state=open&per_page=100" --jq '.[] | select(.pull_request|not) | "#\(.number) blocked by \(.issue_dependencies_summary.blocked_by), blocking \(.issue_dependencies_summary.blocking), sub-issues \(.sub_issues_summary.total)"'`. To list one issue's blockers, run `gh api "repos/joshwlivingston/bot-sessions/issues/<n>/dependencies/blocked_by" --jq 'map("#\(.number) \(.state)")'`.
- Check the parent with `gh api "repos/joshwlivingston/bot-sessions/issues/<n>/parent" --jq '"#\(.number) \(.state)"'`, where a 404 means the issue lacks one. Check sub-issues with `gh api "repos/joshwlivingston/bot-sessions/issues/<n>/sub_issues" --jq 'map("#\(.number) \(.state)")'`. Pick an open sub-issue instead of the parent.
- Read every open issue's body and comments, beyond the titles. Look for "Depends on", issues named in questions or criteria, and work another issue would redo. A dependency found only in text is a missing blocker. Propose adding it.
- List open pull requests with `gh pr list --state open --limit 1000 --json number,title,closingIssuesReferences --jq '.[] | "#\(.number) \(.title) closes \(.closingIssuesReferences|map("#\(.number)")|join(" "))"'`. Read each body (`gh pr view <n>`) for issues it names without closing.
- Run `bot-sessions status`. An issue it lists under Executing is already in progress, by an open PR or an execute session.

Skip an issue with an open blocker or an open dependency, or one that `bot-sessions status` lists as executing. Check the parent's blockers too. When recommending an issue, name each dependency found, or say that the issue is free of dependencies.

Before presenting an issue, incidental ones included:

1. The body follows [Issues](#issues).
2. The body lists acceptance criteria as checkable items, or the message that shows the draft names the exemption in [Issues](#issues) and why it applies.
3. Every sentence follows [What a person reads](#what-a-person-reads).

Before starting:

1. `git status` shows a clean tree on `main`, or a clean worktree detached at `origin/main`.
2. A search with `gh issue list --search "<keywords>"` shows that the work lacks an issue.
3. roborev reviews this repository. If it doesn't, stop and tell the maintainer. Other reviews can't replace it.

Before opening a PR:

1. Every check passes. Every changed document renders.
2. `git log --oneline origin/main..HEAD` shows clean, logical history.
3. Review acceptance criteria. Reread the issue. Check the branch against each criterion, or against the stated outcome if the issue lacks criteria.
    - Map each criterion to its code and its evidence. Behavior needs a passing test. Docs and config need a concrete check, such as the doc diff or a clean run. Count evidence and ignore intent.
    - Finish an unmet criterion now, or list it as a deviation with the reason.
    - A functional change outside every criterion is scope creep. Move it to its own issue. Required formatting, generated files and fixes to earlier commits are exempt.
    - Report the mapping to the maintainer before writing the final PR body. Don't put it in the PR body.

## Tests

- New code gets a test.
- Put new tests next to similar ones.
- Keep tests minimal, with few comments.
- Assert on the value or the error itself instead of only success or failure. Add a control that succeeds.
- Prefer snapshots for text a person or model reads. Accept a changed snapshot only after reading the diff.
- After adding a check, break what it guards, watch it fail, then restore it.

## Comments

- Comments say why. They leave out what the code does.

## Spending

- Any paid model call needs the maintainer's go-ahead each time.

## Proofreading

When asked to proofread a file:

- Start with a TODO list, one item per top-level section.
- Work paragraph by paragraph.
- Fix spelling, grammar and small problems without asking.
- Mark unclear or ambiguous sentences with a FIXME comment.
- Report only what you changed.
<!-- bot-sessions:end -->

## This project

Rules for this repository go here.

### Code layout

Commands live in `package main`. Code that wraps one external program or forms its own boundary lives in its own package under `internal/`. The guard in `internal/guard` is one such package.

### Cutting a release

Only the release pull request changes `CHANGELOG.md`. Feature branches leave it as it is.

1. Fetch `main` and the tags with `git fetch --tags origin`. Then create the release branch with `git switch -c chore/release-<tag> origin/main`.
2. Run `go run ./internal/cmd/changelog cut <tag>`. It replaces the `Unreleased` section with a `<tag>` section that lists the issues closed by the pull requests merged since the previous tag. Read the diff.
3. Commit `CHANGELOG.md`, open the pull request and squash-merge it. If `main` moves before the merge, rebase the branch and run `cut` again.
4. Find the squash commit's sha with `gh pr view <n> --json mergeCommit --jq .mergeCommit.oid`, where `<n>` is the release pull request's number. Run `git fetch origin`, then tag the commit with `git tag <tag> <sha>` and push the tag with `git push origin <tag>`. The release workflow publishes the tag's `CHANGELOG.md` section as the release notes, and it fails when the section is missing.
