# Changelog

## v0.4.0-alpha

### Breaking changes

- Run `bot-sessions` commands on Cobra ([#233](https://github.com/joshwlivingston/bot-sessions/issues/233)).
- Remove .bot-sessions.json and read the remotes from the clone ([#241](https://github.com/joshwlivingston/bot-sessions/issues/241)).
- Pass the hooks and rules when a session starts instead of writing them into the repository ([#244](https://github.com/joshwlivingston/bot-sessions/issues/244)).
- Move `bot-sessions` issue behind a create subcommand ([#248](https://github.com/joshwlivingston/bot-sessions/issues/248)).
- Draft an issue in a new session with `bot-sessions` issue draft ([#249](https://github.com/joshwlivingston/bot-sessions/issues/249)).
- Rename the workflow's execute step to build ([#274](https://github.com/joshwlivingston/bot-sessions/issues/274)).
- Split the shared rules into one file per topic instead of size-cut parts ([#305](https://github.com/joshwlivingston/bot-sessions/issues/305)).
- Run the next workflow step for an issue with `bot-sessions start` N ([#363](https://github.com/joshwlivingston/bot-sessions/issues/363)).

### Features

- Add `bot-sessions` plan N to open a plan session ([#120](https://github.com/joshwlivingston/bot-sessions/issues/120)).
- Show only the issues that one issue blocks in `bot-sessions status` ([#143](https://github.com/joshwlivingston/bot-sessions/issues/143)).
- Inject the shared rules at session start instead of writing them into AGENTS.md ([#227](https://github.com/joshwlivingston/bot-sessions/issues/227)).
- Add one-letter short flags to `bot-sessions` commands ([#228](https://github.com/joshwlivingston/bot-sessions/issues/228)).
- Restart an issue's session in its worktree with `bot-sessions` restart ([#229](https://github.com/joshwlivingston/bot-sessions/issues/229)).
- Show the stale plan state as stale in `bot-sessions status` ([#232](https://github.com/joshwlivingston/bot-sessions/issues/232)).
- --version prints dev for binaries installed with go install ([#246](https://github.com/joshwlivingston/bot-sessions/issues/246)).
- Add short forms for the remaining `bot-sessions` flags ([#254](https://github.com/joshwlivingston/bot-sessions/issues/254)).
- Shorten the first prompt of a draft session to match plan and execute ([#258](https://github.com/joshwlivingston/bot-sessions/issues/258)).
- Let a repository opt in so every Claude session in it gets the rules and the guard ([#264](https://github.com/joshwlivingston/bot-sessions/issues/264)).
- Show what one issue waits on and what it blocks in one `bot-sessions status` run ([#267](https://github.com/joshwlivingston/bot-sessions/issues/267)).
- Run any `bot-sessions` command on another repository with -C ([#268](https://github.com/joshwlivingston/bot-sessions/issues/268)).
- Merge an issue's pull request with `bot-sessions` merge ([#271](https://github.com/joshwlivingston/bot-sessions/issues/271)).
- Approve a plan session's plan with `bot-sessions` approve ([#272](https://github.com/joshwlivingston/bot-sessions/issues/272)).
- Review an issue's branch against the issue and fix the findings with `bot-sessions` review ([#276](https://github.com/joshwlivingston/bot-sessions/issues/276)).
- Scroll the view during `bot-sessions status` --watch ([#282](https://github.com/joshwlivingston/bot-sessions/issues/282)).
- Approve a plan and open its execute session with one command ([#285](https://github.com/joshwlivingston/bot-sessions/issues/285)).
- Show only the issues whose blockers have all closed in `bot-sessions status` ([#297](https://github.com/joshwlivingston/bot-sessions/issues/297)).
- Approve a plan and open its execute session with `bot-sessions` build ([#311](https://github.com/joshwlivingston/bot-sessions/issues/311)).
- Go back a step from inside a session with `bot-sessions` restart ([#312](https://github.com/joshwlivingston/bot-sessions/issues/312)).
- Override and add shared-rules topics at the repo, user and machine levels ([#322](https://github.com/joshwlivingston/bot-sessions/issues/322)).
- Wait until a session is ready for the next step with `bot-sessions` wait ([#357](https://github.com/joshwlivingston/bot-sessions/issues/357)).
- Ask before `bot-sessions` commands that approve a plan or open or close a session ([#372](https://github.com/joshwlivingston/bot-sessions/issues/372)).
- Open the next session from inside the session it replaces ([#373](https://github.com/joshwlivingston/bot-sessions/issues/373)).
- Sessions run the command that opens the next step ([#374](https://github.com/joshwlivingston/bot-sessions/issues/374)).

### Fixes

- start fails with a wrong fix when origin has no commits ([#118](https://github.com/joshwlivingston/bot-sessions/issues/118)).
- `bot-sessions status` -watch leaves old frames in the scrollback when the view is taller than the window ([#121](https://github.com/joshwlivingston/bot-sessions/issues/121)).
- Sessions end by naming a prompt instead of the `bot-sessions` command that opens the next session ([#129](https://github.com/joshwlivingston/bot-sessions/issues/129)).
- Execute sessions end without saying the work is done or naming `bot-sessions end` ([#164](https://github.com/joshwlivingston/bot-sessions/issues/164)).
- end refuses to close a session whose own shell commands work in its worktree ([#223](https://github.com/joshwlivingston/bot-sessions/issues/223)).
- PowerShell completion prints a debug line in Windows PowerShell 5.1 ([#238](https://github.com/joshwlivingston/bot-sessions/issues/238)).
- Completion requests still print flag errors to stderr ([#243](https://github.com/joshwlivingston/bot-sessions/issues/243)).
- Draft sessions file issues with open questions about behavior that only the maintainer can answer ([#273](https://github.com/joshwlivingston/bot-sessions/issues/273)).
- Help golden files for approve and merge lack the Global Flags section ([#287](https://github.com/joshwlivingston/bot-sessions/issues/287)).
- Issues can leave out acceptance criteria under an exemption in the rules ([#288](https://github.com/joshwlivingston/bot-sessions/issues/288)).
- Plan sessions write the pull request's title and body into the plan ([#292](https://github.com/joshwlivingston/bot-sessions/issues/292)).
- Printed `bot-sessions` commands leave out the -C that the maintainer gave ([#294](https://github.com/joshwlivingston/bot-sessions/issues/294)).
- TestRulesOpenThePullRequestOnce looks for gh pr create in the wrong rules section ([#304](https://github.com/joshwlivingston/bot-sessions/issues/304)).
- TestOptInHooksDoNothingWithoutBotSessions runs WSL bash instead of Git Bash on Windows ([#307](https://github.com/joshwlivingston/bot-sessions/issues/307)).
- The review gate blocks on a roborev job that failed without a review ([#355](https://github.com/joshwlivingston/bot-sessions/issues/355)).
- Guard skips its prompt for `bot-sessions` merge when -C comes first ([#369](https://github.com/joshwlivingston/bot-sessions/issues/369)).
- A review session re-reviews its own fixes instead of restarting ([#381](https://github.com/joshwlivingston/bot-sessions/issues/381)).
- The root package's tests fail to compile because `sessionRecord` can't be compared ([#384](https://github.com/joshwlivingston/bot-sessions/issues/384)).

### Documentation

- The issue checklist leaves out the duplicate search and the parent and blockers ([#217](https://github.com/joshwlivingston/bot-sessions/issues/217)).
- Mark breaking changes in the changelog ([#237](https://github.com/joshwlivingston/bot-sessions/issues/237)).
- Sessions run the full test suite and builds after every change ([#296](https://github.com/joshwlivingston/bot-sessions/issues/296)).
- Trim the README to a diagram and one command per step, and keep it there with a rule ([#306](https://github.com/joshwlivingston/bot-sessions/issues/306)).
- Draft and file linked issues together in one draft session ([#316](https://github.com/joshwlivingston/bot-sessions/issues/316)).
- Sessions run no builds or tests on the maintainer's machine ([#317](https://github.com/joshwlivingston/bot-sessions/issues/317)).
- The rules files break the writing rules they state ([#341](https://github.com/joshwlivingston/bot-sessions/issues/341)).
- Command help text breaks the writing rules ([#342](https://github.com/joshwlivingston/bot-sessions/issues/342)).
- The README leaves N unexplained and names `bot-sessions` a workflow ([#343](https://github.com/joshwlivingston/bot-sessions/issues/343)).
- Code comments break the writing rules ([#344](https://github.com/joshwlivingston/bot-sessions/issues/344)).
- The release skill says "in the same turn" instead of the rules' wording ([#345](https://github.com/joshwlivingston/bot-sessions/issues/345)).
- The doctor opt-in warning breaks the writing rules ([#346](https://github.com/joshwlivingston/bot-sessions/issues/346)).
- The prune summary uses "the ___ of the ___" wording ([#348](https://github.com/joshwlivingston/bot-sessions/issues/348)).
- Show the workflow as a diagram in the README, and require it in the README rule ([#356](https://github.com/joshwlivingston/bot-sessions/issues/356)).
- Show the whole workflow cycle in the README diagram ([#366](https://github.com/joshwlivingston/bot-sessions/issues/366)).
- Show each next-step command in the rules with -C and the current command names ([#371](https://github.com/joshwlivingston/bot-sessions/issues/371)).
- Show in the README diagram that a finding can come from any session or from CI ([#383](https://github.com/joshwlivingston/bot-sessions/issues/383)).

### CI

- Run the full test suite on main every 30 minutes ([#314](https://github.com/joshwlivingston/bot-sessions/issues/314)).

### Other

- Move Claude Code's flags, settings, hook formats and transcript reading into internal/claude ([#328](https://github.com/joshwlivingston/bot-sessions/issues/328)).
- Move the remaining gh, git and roborev calls and output parsing into their adapters ([#329](https://github.com/joshwlivingston/bot-sessions/issues/329)).
- Open, find and end sessions through one session-runner interface in internal/runner ([#331](https://github.com/joshwlivingston/bot-sessions/issues/331)).
- Add the git, gh, roborev and claude adapter packages and a test that guards them ([#335](https://github.com/joshwlivingston/bot-sessions/issues/335)).

## v0.3.0-alpha

### Features

- `bot-sessions continue` replaces each finished plan session with an execute session ([#93](https://github.com/joshwlivingston/bot-sessions/issues/93)).
- `bot-sessions doctor` marks each check as `ok`, `warn` or `fail`, and prints its fix under it ([#109](https://github.com/joshwlivingston/bot-sessions/issues/109)).
- `bot-sessions status -label` lists only the issues that carry the label ([#125](https://github.com/joshwlivingston/bot-sessions/issues/125)).
- `bot-sessions status N...` lists only the named issues ([#142](https://github.com/joshwlivingston/bot-sessions/issues/142)).
- The install scripts install a named release from the tag passed as their first argument ([#193](https://github.com/joshwlivingston/bot-sessions/issues/193)).
- Every GitHub write asks in the permission prompt, and the prompt is the only approval ([#195](https://github.com/joshwlivingston/bot-sessions/issues/195)).
- `bot-sessions status -chain N...` lists the named issues and every open issue they wait on ([#209](https://github.com/joshwlivingston/bot-sessions/issues/209)).
- `bot-sessions doctor` reports a missing CI workflow or pre-commit hook, and a rules block that differs from the installed version ([#210](https://github.com/joshwlivingston/bot-sessions/issues/210)).

### Fixes

- `bot-sessions status -watch` writes plain text to a file or a pipe ([#103](https://github.com/joshwlivingston/bot-sessions/issues/103)).
- A plan counts as stale after any change to its issue ([#148](https://github.com/joshwlivingston/bot-sessions/issues/148)).
- On Windows, the install script replaces `bot-sessions` while sessions run from it ([#185](https://github.com/joshwlivingston/bot-sessions/issues/185)).
- On Windows, `prune`, `end` and `start` keep a worktree that another program works in ([#188](https://github.com/joshwlivingston/bot-sessions/issues/188)).
- `bot-sessions status` names the open blockers of an executing issue ([#214](https://github.com/joshwlivingston/bot-sessions/issues/214)).

### Documentation

- The README describes one path from install to a merged pull request ([#192](https://github.com/joshwlivingston/bot-sessions/issues/192)).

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
