---
name: release
description: Cut a bot-sessions release for the given tag. Creates the release branch, writes and rewrites the CHANGELOG.md section, and hands over the push, pull request and tag commands.
argument-hint: <tag>
disable-model-invocation: true
---

# Cut release $ARGUMENTS

Follow the steps in order. When a step says to stop, report why and end the turn.

1. Check that `$ARGUMENTS` is one tag, such as `v0.3.0-alpha`, and that `git status` shows a clean tree. Otherwise stop.
2. Run `git fetch --tags origin`. Then run `git switch -c chore/release-$ARGUMENTS origin/main`.
3. Run `go run ./internal/cmd/changelog cut $ARGUMENTS`. `cut` stops when no pull requests merged since the previous tag and when the tag fails to follow the previous tag. If it fails, report its message, switch back to the previous branch or commit, run `git branch -D chore/release-$ARGUMENTS`, and stop.
4. Commit `CHANGELOG.md` as `chore: cut the $ARGUMENTS section in CHANGELOG.md`.
5. Rewrite each line in the new section to describe present behavior and to follow "What a person reads" in `AGENTS.md`. Keep each issue link, the headings and the order of the lines. Commit `CHANGELOG.md` as `docs: describe the $ARGUMENTS changes as present behavior`. Show the output of `git diff HEAD~1` in full.
6. Handle the roborev reviews of both commits, following "Branch, commit, review, merge" in `AGENTS.md`.
7. Hand over the remaining commands in one message. Each command names the worktree's full path as `<worktree>` and runs from any folder.
    - Push the branch with `git -C <worktree> push -u origin chore/release-$ARGUMENTS`.
    - Open the pull request with `gh pr create --repo joshwlivingston/bot-sessions --base main --head chore/release-$ARGUMENTS --title "chore: release $ARGUMENTS" --body-file <path>`. Show the body in a fenced code block, and follow "Who does what" in `AGENTS.md` for the approval.
    - After the squash merge, find the squash commit's sha with `gh pr view <n> --repo joshwlivingston/bot-sessions --json mergeCommit --jq .mergeCommit.oid`, where `<n>` is the pull request's number. Then run `git -C <worktree> fetch origin`, `git -C <worktree> tag $ARGUMENTS <sha>` and `git -C <worktree> push origin $ARGUMENTS`.
    - The release workflow publishes the tag's `CHANGELOG.md` section as the release notes. It fails when the section is missing.
    - If `main` moves before the merge, you rebase the branch onto `origin/main` and repeat the `cut` and rewrite steps.
