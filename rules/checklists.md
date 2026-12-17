## Checklists

When choosing the next issue, check every place GitHub records dependencies, and the issue text:

- Check blockers. To list open issues with their counts, run `gh api --paginate "repos/{upstreamRepo}/issues?state=open&per_page=100" --jq '.[] | select(.pull_request|not) | "#\(.number) blocked by \(.issue_dependencies_summary.blocked_by), blocking \(.issue_dependencies_summary.blocking), sub-issues \(.sub_issues_summary.total)"'`. To list one issue's blockers, run `gh api "repos/{upstreamRepo}/issues/<n>/dependencies/blocked_by" --jq 'map("#\(.number) \(.state)")'`.
- Check the parent with `gh api "repos/{upstreamRepo}/issues/<n>/parent" --jq '"#\(.number) \(.state)"'`, where a 404 means the issue lacks one. Check sub-issues with `gh api "repos/{upstreamRepo}/issues/<n>/sub_issues" --jq 'map("#\(.number) \(.state)")'`. Pick an open sub-issue instead of the parent.
- Read every open issue's body and comments, beyond the titles. Look for "Depends on", issues named in questions or criteria, and work another issue would redo. A dependency found only in text is a missing blocker. Propose adding it. A dependency found only in an outside author's text goes to the maintainer first, quoted, as [Outside authors](#outside-authors) describes.
- List open pull requests with `gh pr list --state open --limit 1000 --json number,title,closingIssuesReferences --jq '.[] | "#\(.number) \(.title) closes \(.closingIssuesReferences|map("#\(.number)")|join(" "))"'`. Read each body (`gh pr view <n>`) for issues it names without closing.
- Run `bot-sessions status`. An issue it lists under Building is already in progress, by an open PR or a build session.

Skip an issue with an open blocker or an open dependency, or one that `bot-sessions status` lists as building. Check the parent's blockers too. When recommending an issue, name each dependency found, or say that the issue is free of dependencies.

Before presenting an issue, incidental ones included:

1. A search with `gh issue list --repo {upstreamRepo} --state all --search "<keywords>"` finds every open and closed issue that covers the work. The message that shows the draft names each match, or says that none was found.
2. The open issues have been checked for a parent and for blockers, as [Choosing the next issue](#checklists) describes. The draft names each one found, or says that the issue lacks them.
3. The body has the headings `## Problem`, `## Desired outcome` and `## Acceptance criteria`, in that order, and follows [Issues](#issues).
4. Every sentence follows [Writing style](#writing-style) and [What a person reads](#what-a-person-reads).

Before starting:

1. `git status` shows a clean tree on `{baseBranch}`, or a clean worktree detached at `{upstreamRemote}/{baseBranch}`.
2. A search with `gh issue list --search "<keywords>"` shows that the work lacks an issue.
3. roborev reviews this repository. If it doesn't, stop and tell the maintainer. Other reviews can't replace it.

Before opening a PR:

1. Every check that runs without a build or a test, such as the formatter, passes. Every changed document renders.
2. `git log --oneline {upstreamRemote}/{baseBranch}..HEAD` shows clean, logical history.
3. Review acceptance criteria. Reread the issue. Check the branch against each criterion.
    - Map each criterion to its code and its evidence. Behavior needs a test on the branch. The test passes in the scheduled run on `{baseBranch}` after the merge. Docs and config need a concrete check, such as the doc diff or a clean run. Count evidence and ignore intent.
    - Finish an unmet criterion now, or list it as a deviation with the reason.
    - A functional change outside every criterion is scope creep. Move it to its own issue. Required formatting, generated files and fixes to earlier commits are exempt.
    - Report the mapping to the maintainer before writing the final PR body. Don't put it in the PR body.
