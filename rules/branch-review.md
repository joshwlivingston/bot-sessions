## Branch review

A review session checks the branch against #N and every issue that its PR closes. It reads each issue as [Outside authors](#outside-authors) describes. After fix commits, wait for their commit reviews as [Branch, commit, review, merge](#branch-commit-review-merge) describes. Then show `bot-sessions -C <main worktree> restart N --reason "<what was fixed>"` in a fenced code block and run it. A new review session reviews the branch from a clean context, without a round limit.

1. Run `bot-sessions review-branch`. Wait with `roborev wait --job <id>`, and read the review with `roborev show --job <id>`.
2. On `Verdict: fail`, handle each finding:
    - Finish each unmet criterion in a new commit.
    - Remove each change outside every criterion in a new commit, and send it to `bot-sessions draft`.
    - Decline a finding with a one-line reason when it names an exempt change, misreads a criterion, or asks for a criterion that the branch can't meet. Record the reason with `roborev comment <id> "<reason>"`. The PR lists each declined unmet criterion as a deviation.
    - When the plan is wrong, run `bot-sessions -C <main worktree> restart N --mode plan --reason "<text>"`. When a finding needs planned work that the build session left undone, run the same command with `--mode build`. Show the command in a fenced code block first.
3. Run `roborev close <id>`.
4. Submit the PR when the review passed, or when each finding was declined without a new commit. The step is the same when the branch already has an open PR.
    - Run `roborev list --open`, and resolve or close everything on the branch. Run the [Before opening a PR](#checklists) checklist.
    - Write the PR's final title and body from [Pull requests](#pull-requests). Save them in `plans/N.pr.md` in the main worktree: the title on the first line, a blank line, then the body.
    - Show the draft in chat with the items that [Who does what](#who-does-what) lists, with the base branch `{baseBranch}`. Leave out the PR number when the branch lacks an open PR.
    - End the turn with the submit command in a fenced code block, such as `bot-sessions -C C:\projects\app submit 60`, with the main worktree's full path. Don't run it. [Who does what](#who-does-what) names who runs it.
5. After the PR is merged, as [Who does what](#who-does-what) describes, check with `gh pr view` and `gh issue view` that the PR is merged and each issue it closes is closed. Then send the session's last message:
    - The first line names the merged PR and each closed issue, e.g. `#17 is merged, and #16 is closed.`
    - After the first line comes the command that closes the session, in a fenced code block, such as `bot-sessions -C C:\projects\app end 16`, with the main worktree's full path.
    - Next comes a list with one item for each step that the maintainer still does by hand. When every step is done, the list says `Nothing is left to do.`
    - Evidence, such as CI runs, comes after that list.
    - After the message, run the command that closes the session, as [Draft, plan, build, review](#draft-plan-build-review) describes.

A Stop hook lets the turn end only after the newest branch review of HEAD is done and closed. When that review failed, the turn can also end after the maintainer approves `bot-sessions review-gate --skip <id>`. After `restart`, the turn ends without a branch review of HEAD.
