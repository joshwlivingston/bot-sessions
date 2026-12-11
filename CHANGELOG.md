# Changelog

## v0.3.0-alpha

### Features

- Move finished plan sessions to execute with `bot-sessions` continue ([#93](https://github.com/joshwlivingston/bot-sessions/issues/93)).
- Mark each `bot-sessions doctor` line as passing or failing and list the fixes at the end ([#109](https://github.com/joshwlivingston/bot-sessions/issues/109)).
- Show only issues with a given label in `bot-sessions status` ([#125](https://github.com/joshwlivingston/bot-sessions/issues/125)).
- Show only the named issues in `bot-sessions status` ([#142](https://github.com/joshwlivingston/bot-sessions/issues/142)).
- Install a named release without setting an environment variable ([#193](https://github.com/joshwlivingston/bot-sessions/issues/193)).
- Make the permission prompt the only approval for GitHub writes ([#195](https://github.com/joshwlivingston/bot-sessions/issues/195)).
- Show an issue and every open issue it waits on in `bot-sessions status` ([#209](https://github.com/joshwlivingston/bot-sessions/issues/209)).
- Report in doctor when the CI workflow, the pre-commit hook or the rules block is missing or out of date ([#210](https://github.com/joshwlivingston/bot-sessions/issues/210)).

### Fixes

- Keep escape codes out of `bot-sessions status` -watch output that goes to a file or pipe ([#103](https://github.com/joshwlivingston/bot-sessions/issues/103)).
- Plans stay marked as ready after their issue's title or body changes ([#148](https://github.com/joshwlivingston/bot-sessions/issues/148)).
- Install on Windows while a session runs ([#185](https://github.com/joshwlivingston/bot-sessions/issues/185)).
- prune deletes a worktree's files while an untracked process runs in it ([#188](https://github.com/joshwlivingston/bot-sessions/issues/188)).
- `bot-sessions status` hides the blockers of an executing issue ([#214](https://github.com/joshwlivingston/bot-sessions/issues/214)).

### Documentation

- Trim the README back to one path from install to a merged pull request ([#192](https://github.com/joshwlivingston/bot-sessions/issues/192)).

## v0.2.2-alpha

### Features

- One `approve` reply in chat runs several issue, comment and pull request writes without an additional prompt ([#150](https://github.com/joshwlivingston/bot-sessions/issues/150)).

## v0.2.1-alpha

### Fixes

- A `gh` write approved in chat runs without a prompt when `--repo` follows the subcommand. A `gh pr create` with `--head` runs without a prompt when the approved draft shows the head branch. Its permission prompt shows the head branch ([#177](https://github.com/joshwlivingston/bot-sessions/issues/177)).

## v0.2.0-alpha

### Features

- `bot-sessions doctor` and each command's tool check report a git, gh, claude or roborev that is too old, with the command that updates it ([#73](https://github.com/joshwlivingston/bot-sessions/issues/73)).
- The install scripts install a pre-release or a chosen version ([#77](https://github.com/joshwlivingston/bot-sessions/issues/77)).
- `bot-sessions start -all` opens a session for every issue that is ready now ([#82](https://github.com/joshwlivingston/bot-sessions/issues/82)).
- The permission prompt for a GitHub write names the action, the repository and the issue or PR number, and shows the full body unless chat already showed it ([#83](https://github.com/joshwlivingston/bot-sessions/issues/83)).
- A GitHub write that sends a title or body is approved once, in chat ([#84](https://github.com/joshwlivingston/bot-sessions/issues/84)).
- `.bot-sessions.json` names the push and upstream remotes, for working from a fork ([#89](https://github.com/joshwlivingston/bot-sessions/issues/89)).
- `bot-sessions start` and `bot-sessions end` accept a pull request number and act on the issues it closes ([#91](https://github.com/joshwlivingston/bot-sessions/issues/91)).
- The README describes installing from `main`, and `bot-sessions doctor` warns when several `bot-sessions` binaries are on PATH ([#92](https://github.com/joshwlivingston/bot-sessions/issues/92)).
- `bot-sessions status` shows each issue's full title ([#97](https://github.com/joshwlivingston/bot-sessions/issues/97)).
- `bot-sessions status` shows each issue's labels ([#98](https://github.com/joshwlivingston/bot-sessions/issues/98)).
- `bot-sessions status` lists every blocked issue under "Blocked" ([#100](https://github.com/joshwlivingston/bot-sessions/issues/100)).
- `CHANGELOG.md` lists the issues that each release closes ([#102](https://github.com/joshwlivingston/bot-sessions/issues/102)).
- `bot-sessions status -search` lists only the issues whose title contains a text ([#122](https://github.com/joshwlivingston/bot-sessions/issues/122)).
- Every command prints its usage and exits 0 for `-h` and `--help` ([#124](https://github.com/joshwlivingston/bot-sessions/issues/124)).
- `bot-sessions issue` creates an issue with its labels, blockers and parent after one approval ([#126](https://github.com/joshwlivingston/bot-sessions/issues/126)).

### Fixes

- The shared rules record each dependency as a GitHub blocker, and `bot-sessions status` reads dependencies only from blockers ([#81](https://github.com/joshwlivingston/bot-sessions/issues/81)).
- On Windows, `bot-sessions end` and replacing a plan session with its execute session remove the session from Remote sessions ([#85](https://github.com/joshwlivingston/bot-sessions/issues/85)).
- `bot-sessions start`, `end` and `prune` wait for a worktree's roborev reviews before they remove the worktree ([#110](https://github.com/joshwlivingston/bot-sessions/issues/110)).
- `bot-sessions start`, `end` and `prune` finish closing a session after git fails to delete its worktree folder on Windows ([#127](https://github.com/joshwlivingston/bot-sessions/issues/127)).
- The guard's prompt names the right repository when `--repo` follows the gh subcommand ([#151](https://github.com/joshwlivingston/bot-sessions/issues/151)).
- `bot-sessions status` says when the repository has no open issues ([#152](https://github.com/joshwlivingston/bot-sessions/issues/152)).
- The shared rules require acceptance criteria in an issue, unless the issue changes no behavior or rule ([#160](https://github.com/joshwlivingston/bot-sessions/issues/160)).

### Other

- The tests run on Windows without starting roborev reviews ([#70](https://github.com/joshwlivingston/bot-sessions/issues/70)).
- The guard and its shell parser live in the `internal/guard` package ([#144](https://github.com/joshwlivingston/bot-sessions/issues/144)).

## v0.1.0-alpha

### Features

- Adopt a repository with `bot-sessions init` ([#2](https://github.com/joshwlivingston/bot-sessions/issues/2)).
- Update shared rules with `bot-sessions sync` ([#3](https://github.com/joshwlivingston/bot-sessions/issues/3)).
- Check a repository with `bot-sessions check` ([#4](https://github.com/joshwlivingston/bot-sessions/issues/4)).
- Open plan and execute sessions with `bot-sessions launch` ([#5](https://github.com/joshwlivingston/bot-sessions/issues/5)).
- Keep local edits to the shared rules through sync ([#8](https://github.com/joshwlivingston/bot-sessions/issues/8)).
- Install the `bot-sessions check` as a pre-commit hook ([#10](https://github.com/joshwlivingston/bot-sessions/issues/10)).
- Add the `bot-sessions check` to GitHub Actions ([#12](https://github.com/joshwlivingston/bot-sessions/issues/12)).
- Show what is planned, executing and ready next in a repository ([#17](https://github.com/joshwlivingston/bot-sessions/issues/17)).
- Report missing or signed-out tools before a command runs ([#24](https://github.com/joshwlivingston/bot-sessions/issues/24)).
- Keep the `bot-sessions status` view open and refreshing ([#32](https://github.com/joshwlivingston/bot-sessions/issues/32)).
- Track and clean up the sessions that `bot-sessions` starts ([#35](https://github.com/joshwlivingston/bot-sessions/issues/35)).
- Wait for the last roborev review before the execute session's hand-over ([#61](https://github.com/joshwlivingston/bot-sessions/issues/61)).
- Require approval in a permission prompt before sessions write to GitHub ([#63](https://github.com/joshwlivingston/bot-sessions/issues/63)).
