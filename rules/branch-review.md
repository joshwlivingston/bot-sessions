## Branch review

A review session checks the branch against #N and every issue that its PR closes, and checks the PR's title and body. After fixes to the branch or to the draft, restart the review as [Restart after a fix](#restart-after-a-fix) describes.

1. Run `bot-sessions review-branch`. It queues two reviews. The diff review checks the diff against the issues. The PR review checks the PR's title and body against the diff, the issues and [Pull requests](#pull-requests). Wait for each with `roborev wait --job <id>`, and read each with `roborev show --job <id>`.
2. On `Verdict: fail` in the diff review, handle each finding:
    - Finish each unmet criterion in a new commit.
    - Remove each change outside every criterion in a new commit, and send it to `bot-sessions draft`, unless the PR lists the change as a deviation with a reason.
    - Decline a finding with a one-line reason when it names an exempt change, misreads a criterion, or asks for a criterion that the branch can't meet. Decline a finding that names a deviation that the PR lists with a reason, without asking the maintainer. Record the reason with `roborev comment <id> "<reason>"`. The PR lists each declined unmet criterion as a deviation.
    - When the plan is wrong, run `bot-sessions -C <main worktree> restart N --mode plan --reason "<text>"` with the [run tool](#the-run-tool). When a finding needs planned work that the build session left undone, run the same command with `--mode build`. Show the command in a fenced code block first.
3. On `Verdict: fail` in the PR review, fix each finding in `plans/N.pr.md` in the main worktree, or decline it with a one-line reason. Record the reason with `roborev comment <id> "<reason>"`.
4. Run `roborev close <id>` for each review.
5. Run `roborev list --open`, and resolve or close everything on the branch. Run the [Before opening a PR](#checklists) checklist.
    - When a finding led to a fix commit or a change to the draft, restart the review as [Restart after a fix](#restart-after-a-fix) describes.
    - Wait for the PR's CI run on HEAD with `gh pr checks <pr> --repo {upstreamRepo} --watch`. Check that the PR merges into `{baseBranch}` without conflicts with `gh pr view <pr> --repo {upstreamRepo} --json mergeable`, which prints `MERGEABLE` when it does.
    - On a failed CI run, read the failure with `gh run view <run id> --repo {upstreamRepo} --log-failed`, and fix it in new commits. On a conflict, run `git fetch {upstreamRemote}` and `git merge {upstreamRemote}/{baseBranch}`, and resolve each conflict in the merge commit. Then restart the review as [Restart after a fix](#restart-after-a-fix) describes, which runs `bot-sessions submit N`.
    - When the PR's CI run on HEAD passed, the PR merges without conflicts, and both reviews passed or each finding was declined, the PR waits for the maintainer's `bot-sessions merge N`, as [Who does what](#who-does-what) describes. When the auto file that applies to #N lists `merge`, show `bot-sessions -C <main worktree> merge N` in a fenced code block and run it with the [run tool](#the-run-tool) instead, then go on to the session's last message.
6. After the PR is merged, check with `gh pr view` and `gh issue view` that the PR is merged and each issue it closes is closed. Then send the session's last message:
    - The first line names the merged PR and each closed issue, e.g. `#17 is merged, and #16 is closed.`
    - After the first line comes the command that closes the session, in a fenced code block, such as `bot-sessions -C C:\projects\app end 16`, with the main worktree's full path.
    - Next comes a list with one item for each step that the maintainer still does by hand. When every step is done, the list says `Nothing is left to do.`
    - Evidence, such as CI runs, comes after that list.
    - After the message, run the command that closes the session, as [Draft, plan, build, review](#draft-plan-build-review) describes.

A Stop hook lets the turn end only after both branch reviews of HEAD, the diff review and the PR review, are done and closed, the PR's CI run on HEAD passed, and the PR merges without conflicts. When a review job ends with status `failed`, the maintainer's approved `bot-sessions review-gate --skip <id>`, which the session runs with the [run tool](#the-run-tool), counts in place of that review. When a review stays queued or running for 10 minutes, the Stop hook lets the turn end with a message that names the job's id and status. After `restart`, the turn ends without a branch review of HEAD.

### Restart after a fix

- Wait for each fix commit's review as [Branch, commit, review, merge](#branch-commit-review-merge) describes.
- Update `plans/N.pr.md` in the main worktree when the title or body changes. Show the draft with `bot-sessions show submit N`, as [Drafts and writes](#drafts-and-writes) describes.
- Show `bot-sessions -C <main worktree> submit N` and run it with the [run tool](#the-run-tool).
- Show `bot-sessions -C <main worktree> restart N --reason "<what was fixed>"` in a fenced code block and run it with the [run tool](#the-run-tool). A new review session reviews the branch and the PR from a clean context, without a round limit.
