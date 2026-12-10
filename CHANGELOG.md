# Changelog

## v0.2.0-alpha

### Features

- Report tool versions too old for `bot-sessions` before a command runs ([#73](https://github.com/joshwlivingston/bot-sessions/issues/73)).
- Install a pre-release or a chosen version with the install scripts ([#77](https://github.com/joshwlivingston/bot-sessions/issues/77)).
- Start a session for every ready issue with one command ([#82](https://github.com/joshwlivingston/bot-sessions/issues/82)).
- Make the full text of a GitHub write readable before approving it ([#83](https://github.com/joshwlivingston/bot-sessions/issues/83)).
- Approve a GitHub write once instead of in chat and again in the prompt ([#84](https://github.com/joshwlivingston/bot-sessions/issues/84)).
- Configure the push and upstream remotes instead of assuming origin ([#89](https://github.com/joshwlivingston/bot-sessions/issues/89)).
- Start or end a session by the number of the pull request that closes its issue ([#91](https://github.com/joshwlivingston/bot-sessions/issues/91)).
- Document installing from main, and warn in doctor when several `bot-sessions` binaries are on PATH ([#92](https://github.com/joshwlivingston/bot-sessions/issues/92)).
- Show each issue's full title in `bot-sessions status` ([#97](https://github.com/joshwlivingston/bot-sessions/issues/97)).
- Show each issue's labels in `bot-sessions status` ([#98](https://github.com/joshwlivingston/bot-sessions/issues/98)).
- Group every blocked issue under "Blocked" in `bot-sessions status` ([#100](https://github.com/joshwlivingston/bot-sessions/issues/100)).
- Keep a changelog that lists the issues each release closes ([#102](https://github.com/joshwlivingston/bot-sessions/issues/102)).
- Show only issues whose title contains a text in `bot-sessions status` ([#122](https://github.com/joshwlivingston/bot-sessions/issues/122)).
- Print usage and exit 0 for -h and --help on every command ([#124](https://github.com/joshwlivingston/bot-sessions/issues/124)).
- Approve an issue's creation, labels, blockers and parent in one prompt ([#126](https://github.com/joshwlivingston/bot-sessions/issues/126)).

### Fixes

- TestPruneAsksBeforeRemovingWork fails on Windows when git can't delete the worktree ([#70](https://github.com/joshwlivingston/bot-sessions/issues/70)).
- `bot-sessions status` lists an issue as ready when its body or plan names an open dependency ([#81](https://github.com/joshwlivingston/bot-sessions/issues/81)).
- `bot-sessions end` leaves the session listed under Remote sessions on Windows ([#85](https://github.com/joshwlivingston/bot-sessions/issues/85)).
- prune fails to remove a worktree while a roborev review runs in it ([#110](https://github.com/joshwlivingston/bot-sessions/issues/110)).
- start and prune stay stuck after git fails to delete a worktree folder on Windows ([#127](https://github.com/joshwlivingston/bot-sessions/issues/127)).
- Guard's prompt names the wrong repository when --repo follows the subcommand ([#151](https://github.com/joshwlivingston/bot-sessions/issues/151)).
- `bot-sessions status` prints nothing when the repository has no open issues ([#152](https://github.com/joshwlivingston/bot-sessions/issues/152)).
- Issue drafts leave out acceptance criteria ([#160](https://github.com/joshwlivingston/bot-sessions/issues/160)).

### Other

- Move the guard and its shell parser into internal/guard ([#144](https://github.com/joshwlivingston/bot-sessions/issues/144)).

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
