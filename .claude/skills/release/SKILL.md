---
name: release
description: Cut a bot-sessions release for the given tag. Creates the release branch, writes and rewrites the CHANGELOG.md section, opens the pull request, and hands over the push and tag commands.
argument-hint: <tag>
disable-model-invocation: true
---

# Cut release $ARGUMENTS

Follow the steps in order. When a step says to stop, report why and end the turn. Each command you hand over names the worktree's full path as `<worktree>` and runs from any folder.

1. **Check.** Check that `$ARGUMENTS` is one tag, such as `v0.3.0-alpha`, and that `git status` shows a clean tree. Otherwise stop.
2. **Branch.** Run `git fetch --tags origin`. Then run `git switch -c chore/release-$ARGUMENTS origin/main`.
3. **Cut.** Run `go run ./internal/cmd/changelog cut $ARGUMENTS`. `cut` stops when no pull requests merged since the previous tag and when the tag fails to follow the previous tag. If it fails, report its message, run `git switch --detach origin/main` and `git branch -D chore/release-$ARGUMENTS`, and stop. Otherwise commit `CHANGELOG.md` as `chore: cut the $ARGUMENTS section in CHANGELOG.md`.
4. **Rewrite.** Rewrite each line in the new section to describe present behavior and to follow "What a person reads" in the shared rules. Each line under "Breaking changes" also says what the reader changes, such as deleting the hooks that older versions wrote into `.claude/settings.json`. Keep each issue link, the headings and the order of the lines. Commit `CHANGELOG.md` as `docs: describe the $ARGUMENTS changes as present behavior`. Show the output of `git diff HEAD~1` in full.
5. **Review.** Handle the roborev reviews of the new commits, following "Branch, commit, review, merge" in the shared rules.
6. **Push.** Ask the maintainer to run `git -C <worktree> push -u origin chore/release-$ARGUMENTS`, and wait for its output.
7. **Pull request.** Show the draft for `gh pr create --repo joshwlivingston/bot-sessions --base main --head chore/release-$ARGUMENTS --title "chore: release $ARGUMENTS" --body-file <path>`, following "Who does what" in the shared rules. Run the command without waiting for a reply, and read it back with `gh pr view`.
8. **Rebase.** If `main` moves before the merge, rebase the branch onto `origin/main`. Then repeat the cut, rewrite and review steps. If `cut` fails during the rebase step, report its message, keep the branch, and stop. Otherwise ask the maintainer to run `git -C <worktree> push --force-with-lease origin chore/release-$ARGUMENTS`.
9. **Tag.** After the maintainer squash-merges the pull request, find the squash commit's sha with `gh pr view <n> --repo joshwlivingston/bot-sessions --json mergeCommit --jq .mergeCommit.oid`, where `<n>` is the pull request's number. Hand over `git -C <worktree> fetch origin`, `git -C <worktree> tag $ARGUMENTS <sha>` and `git -C <worktree> push origin $ARGUMENTS`, with the sha filled in. The release workflow publishes the tag's `CHANGELOG.md` section as the release notes. It fails when the section is missing.
