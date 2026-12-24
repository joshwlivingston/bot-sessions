## Checklists

When choosing the next issue, check every place GitHub records dependencies, and the issue text:

- Check blockers. To list open issues with their parents, blockers and sub-issues and their states, run `bot-sessions search --state open`. To read one issue's parent, blockers and sub-issues, run `bot-sessions info <n>`.
- Check each issue's parent and sub-issues in the output of `bot-sessions search --state open`. An issue without a `Parent:` line lacks a parent. Pick an open sub-issue instead of the parent.
- Read every open issue's body and comments with `bot-sessions info <n>`, beyond the titles. Look for "Depends on", issues named in questions or criteria, and work another issue would redo. A dependency found only in text is a missing blocker. Propose adding it.
- List open pull requests and the issues that each one closes with `bot-sessions search --state open --prs`. Read each body with `bot-sessions info <n>` for issues it names without closing.
- Run `bot-sessions status`. An issue it lists under Planning, Building, Reviewing or Ready to review is already in progress, by a running session or an open PR.

Skip an issue with an open blocker or an open dependency, or one that `bot-sessions status` lists as in progress. Check the parent's blockers too. When recommending an issue, name each dependency found, or say that the issue is free of dependencies.

Before presenting an issue, incidental ones included:

1. A search with `bot-sessions search <keywords>` finds every open and closed issue that covers the work. The message that shows the draft names each match, or says that none was found.
2. The open issues have been checked for a parent and for blockers, as [Choosing the next issue](#checklists) describes. The draft names each one found, or says that the issue lacks them.
3. The body has the headings `## Problem`, `## Desired outcome` and `## Acceptance criteria`, in that order, and follows [Issues](#issues).
4. Every sentence follows [Writing style](#writing-style) and [What a person reads](#what-a-person-reads).

Before starting:

1. `git status` shows a clean tree on `{baseBranch}`, or a clean worktree detached at `{upstreamRemote}/{baseBranch}`.
2. roborev reviews this repository. If it doesn't, stop and tell the maintainer. Other reviews can't replace it.

Before opening a PR:

1. Every check that runs without a build or a test, such as the formatter, passes. Every changed document renders.
2. `git log --oneline {upstreamRemote}/{baseBranch}..HEAD` shows clean, logical history.
3. Review acceptance criteria. Reread the issue. Check the branch against each criterion.
    - Map each criterion to its code and its evidence. Behavior needs a test on the branch. The test passes in the CI run on `{baseBranch}` after the merge. Docs and config need a concrete check, such as the doc diff or a clean run. Count evidence and ignore intent.
    - Finish an unmet criterion now, or list it as a deviation with the reason.
    - A functional change outside every criterion is scope creep. Move it to its own issue, or list it as a deviation with the reason. Required formatting, generated files and fixes to earlier commits are exempt.
    - Report the mapping to the maintainer before writing the final PR body. Don't put it in the PR body.
