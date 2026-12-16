# Changelog

## v0.4.1-alpha

### Features

- An idle shell in a finished session's worktree blocks prune, and the error can't identify it ([#337](https://github.com/joshwlivingston/bot-sessions/issues/337)).
- Run issue draft as `bot-sessions` draft ([#401](https://github.com/joshwlivingston/bot-sessions/issues/401)).
- Accept an issue range such as 395:400 wherever a command takes issue numbers ([#402](https://github.com/joshwlivingston/bot-sessions/issues/402)).
- Name the `bot-sessions session` that blocks a worktree's removal, and stop it with end ([#435](https://github.com/joshwlivingston/bot-sessions/issues/435)).
- End a session only when it is ready and runs a command that guard marks as a hand-off ([#441](https://github.com/joshwlivingston/bot-sessions/issues/441)).
- Run a repository's tests, and draft an issue for each failure, with `bot-sessions` test ([#454](https://github.com/joshwlivingston/bot-sessions/issues/454)).

### Fixes

- Rules and agents say the permission prompt shows a write's full body ([#201](https://github.com/joshwlivingston/bot-sessions/issues/201)).
- Agents file GitHub writes without showing the draft in chat ([#225](https://github.com/joshwlivingston/bot-sessions/issues/225)).
- A session's wrapper holds its closing claim while the unsaved-work question waits ([#338](https://github.com/joshwlivingston/bot-sessions/issues/338)).
- The root package's tests fail to compile because a test reads two of `runWrappedSession`'s three results ([#388](https://github.com/joshwlivingston/bot-sessions/issues/388)).
- `runNext` starts `bot-sessions` outside every adapter, and `TestAdapters` fails ([#395](https://github.com/joshwlivingston/bot-sessions/issues/395)).
- `runSessionHook` names Claude Code's `Stop` event outside `internal/claude`, and `TestClaudeFormats` fails ([#396](https://github.com/joshwlivingston/bot-sessions/issues/396)).
- `TestEndHandsOffInsideReviewSession` fails because `start` needs a GitHub origin ([#397](https://github.com/joshwlivingston/bot-sessions/issues/397)).
- The usage golden files show `start`'s old help line ([#398](https://github.com/joshwlivingston/bot-sessions/issues/398)).
- `TestRulesOverrideLevels` expects the tests topic with `{baseBranch}` left unfilled ([#399](https://github.com/joshwlivingston/bot-sessions/issues/399)).
- `TestSessionHookPlan` writes a plan into a missing `plans` folder ([#400](https://github.com/joshwlivingston/bot-sessions/issues/400)).
- `runSessionHook` names Claude Code's `UserPromptSubmit` event outside `internal/claude`, and `TestClaudeFormats` misses it ([#405](https://github.com/joshwlivingston/bot-sessions/issues/405)).
- Guard's gh write prompt shows expanded or split arguments without a warning ([#406](https://github.com/joshwlivingston/bot-sessions/issues/406)).
- Guard asks before a read-only gh api graphql query that holds a double quote in pwsh 7.3 and later ([#415](https://github.com/joshwlivingston/bot-sessions/issues/415)).
- Guard can't read a PowerShell @'...'@ here-string that holds both a double quote and a dollar sign ([#420](https://github.com/joshwlivingston/bot-sessions/issues/420)).
- Guard can't read a single-quoted -Value argument to Set-Content that holds a dollar sign ([#422](https://github.com/joshwlivingston/bot-sessions/issues/422)).
- Guard fails to compile on main because draftText literals leave out the source field ([#427](https://github.com/joshwlivingston/bot-sessions/issues/427)).
- `internal/guard` fails to compile because `draftText` literals give two of its three fields ([#428](https://github.com/joshwlivingston/bot-sessions/issues/428)).
- The guard package fails to compile on `main` ([#429](https://github.com/joshwlivingston/bot-sessions/issues/429)).
- approve and build say the plan session has shown no plan when the plan is already saved ([#434](https://github.com/joshwlivingston/bot-sessions/issues/434)).
- Two plan sessions for one issue can run in one worktree, and only one is recorded ([#436](https://github.com/joshwlivingston/bot-sessions/issues/436)).
- The guard's shown-draft check covers only a fixed list of write shapes ([#438](https://github.com/joshwlivingston/bot-sessions/issues/438)).
- Guard's issue-creation check misses gh api writes to a full URL ([#439](https://github.com/joshwlivingston/bot-sessions/issues/439)).
- Guard misreads a gh api endpoint that follows a grouped -i short flag ([#440](https://github.com/joshwlivingston/bot-sessions/issues/440)).
- Guard misses the issue-creation check and the prompt's repository for a full-URL gh api endpoint ([#442](https://github.com/joshwlivingston/bot-sessions/issues/442)).
- Guard's issue-creation check misses GraphQL createIssue mutations sent to a full URL ([#445](https://github.com/joshwlivingston/bot-sessions/issues/445)).
- Guard's issue-creation check misses a GraphQL createIssue mutation sent to /graphql ([#455](https://github.com/joshwlivingston/bot-sessions/issues/455)).
- `psArgumentPassing` starts PowerShell outside every adapter, and `TestAdapters` fails ([#456](https://github.com/joshwlivingston/bot-sessions/issues/456)).
- Two Windows tests find that the session wrapper exits with status 1 or waits for Claude Code ([#457](https://github.com/joshwlivingston/bot-sessions/issues/457)).
- Guard's prompt for a restart that doesn't parse says the session hands off its tab ([#466](https://github.com/joshwlivingston/bot-sessions/issues/466)).
- The root package's tests fail to build because two functions are named `runTests` ([#467](https://github.com/joshwlivingston/bot-sessions/issues/467)).
- Guard denies a pull request whose draft the chat showed ([#470](https://github.com/joshwlivingston/bot-sessions/issues/470)).
- `defaultStartDraft` starts `bot-sessions` outside every adapter, and `TestAdapters` fails ([#471](https://github.com/joshwlivingston/bot-sessions/issues/471)).
- The usage golden files lack the `test` command ([#472](https://github.com/joshwlivingston/bot-sessions/issues/472)).
- `TestTestDraftForFailedRun` compares a long path with its 8.3 short form on Windows ([#473](https://github.com/joshwlivingston/bot-sessions/issues/473)).
- TestGuardCommand and TestTestsRunInParallel fail after guard asks about an unshown draft ([#478](https://github.com/joshwlivingston/bot-sessions/issues/478)).

### CI

- Build shared Git fixtures once and run tests in parallel ([#309](https://github.com/joshwlivingston/bot-sessions/issues/309)).
- The scheduled test run on `main` never starts ([#390](https://github.com/joshwlivingston/bot-sessions/issues/390)).

## v0.4.0-alpha

### Breaking changes

- Long flags take two dashes, such as `--mode`, and a long flag with one dash, such as `-mode`, fails with an error that names it. Rewrite each script and alias that passes a long flag with one dash ([#233](https://github.com/joshwlivingston/bot-sessions/issues/233)).
- bot-sessions reads the upstream and push remotes from the clone, and ignores `.bot-sessions.json`. Delete `.bot-sessions.json` from each repository ([#241](https://github.com/joshwlivingston/bot-sessions/issues/241)).
- Sessions that bot-sessions opens get the guard hooks and the shared rules at launch, and `bot-sessions init` and `bot-sessions sync` are removed. Delete the hooks that older versions wrote into `.claude/settings.json`, or run `bot-sessions opt-in` to replace them with the current hooks ([#244](https://github.com/joshwlivingston/bot-sessions/issues/244)).
- `bot-sessions issue create` files an issue, and `bot-sessions issue` without a subcommand files nothing. Replace `bot-sessions issue` with `bot-sessions issue create` in each script that files issues ([#248](https://github.com/joshwlivingston/bot-sessions/issues/248)).
- `bot-sessions issue draft` opens a session that drafts and files an issue, and guard blocks `bot-sessions issue create` and `gh issue create` in every other session. File each finding from a session with `bot-sessions issue draft "<finding>"` ([#249](https://github.com/joshwlivingston/bot-sessions/issues/249)).
- The workflow's third step is called build. Sessions for it start with `build N`, `--mode build` replaces `--mode execute`, and `bot-sessions status` lists these issues under "Building". Replace `--mode execute` with `--mode build`, and end each execute session that an older version opened ([#274](https://github.com/joshwlivingston/bot-sessions/issues/274)).
- The shared rules live in one file per topic, and `bot-sessions rules TOPIC` prints one topic. Replace each `bot-sessions rules N` call with `bot-sessions rules TOPIC`, and find the topics with `bot-sessions rules list` ([#305](https://github.com/joshwlivingston/bot-sessions/issues/305)).
- `bot-sessions start N` finds issue N's step and runs its command, which can be `plan`, `build`, `review`, `merge` or `end`. `start --all` lists the commands and asks once before running them. Add `--yes` to each script that runs `start --all`, and use `--dry-run` to see the commands without running them ([#363](https://github.com/joshwlivingston/bot-sessions/issues/363)).

### Features

- `bot-sessions plan N` opens a plan session for issue N ([#120](https://github.com/joshwlivingston/bot-sessions/issues/120)).
- `bot-sessions status --blocked-by N` lists only the issues that issue N blocks directly ([#143](https://github.com/joshwlivingston/bot-sessions/issues/143)).
- Sessions get the shared rules when they start, and bot-sessions leaves `AGENTS.md` as it is ([#227](https://github.com/joshwlivingston/bot-sessions/issues/227)).
- `bot-sessions` commands accept one-letter short flags, such as `-m` for `--mode` ([#228](https://github.com/joshwlivingston/bot-sessions/issues/228)).
- `bot-sessions restart N` reopens issue N's session in its worktree ([#229](https://github.com/joshwlivingston/bot-sessions/issues/229)).
- `bot-sessions status` shows an issue whose plan is older than the issue with the state `stale` ([#232](https://github.com/joshwlivingston/bot-sessions/issues/232)).
- `bot-sessions --version` prints `dev` for a binary installed with `go install` ([#246](https://github.com/joshwlivingston/bot-sessions/issues/246)).
- The remaining `bot-sessions` flags also have one-letter short forms, and `bot-sessions <command> -h` lists them ([#254](https://github.com/joshwlivingston/bot-sessions/issues/254)).
- A draft session's first prompt is `draft an issue`, with the finding after `Message:` ([#258](https://github.com/joshwlivingston/bot-sessions/issues/258)).
- `bot-sessions opt-in` writes hooks into the repository's `.claude/settings.json`, and every Claude session in the repository then gets the shared rules and the guard ([#264](https://github.com/joshwlivingston/bot-sessions/issues/264)).
- `bot-sessions status --around N` lists issue N, every open issue it waits on, and every open issue it blocks directly ([#267](https://github.com/joshwlivingston/bot-sessions/issues/267)).
- The global `-C DIR` flag runs any `bot-sessions` command on the repository in DIR ([#268](https://github.com/joshwlivingston/bot-sessions/issues/268)).
- `bot-sessions merge N` squash-merges the open pull request that closes issue N ([#271](https://github.com/joshwlivingston/bot-sessions/issues/271)).
- `bot-sessions approve N` approves the plan that issue N's plan session wrote ([#272](https://github.com/joshwlivingston/bot-sessions/issues/272)).
- `bot-sessions review N` opens a review session that checks issue N's branch against the issue and fixes the findings ([#276](https://github.com/joshwlivingston/bot-sessions/issues/276)).
- The view in `bot-sessions status --watch` scrolls ([#282](https://github.com/joshwlivingston/bot-sessions/issues/282)).
- A plan session ends each plan with one command that approves the plan and opens the build session ([#285](https://github.com/joshwlivingston/bot-sessions/issues/285)).
- `bot-sessions status --unblocked-by` lists only the issues whose blockers have all closed ([#297](https://github.com/joshwlivingston/bot-sessions/issues/297)).
- `bot-sessions build N` approves issue N's plan and opens its build session ([#311](https://github.com/joshwlivingston/bot-sessions/issues/311)).
- A session goes back a step by running `bot-sessions restart N --mode <step>` itself, and the command closes the session that ran it ([#312](https://github.com/joshwlivingston/bot-sessions/issues/312)).
- Shared-rules topics can be overridden and added at the repo, user and machine levels, and `bot-sessions rules list` shows where each topic comes from ([#322](https://github.com/joshwlivingston/bot-sessions/issues/322)).
- `bot-sessions wait N` waits until issue N's session is ready for the next step ([#357](https://github.com/joshwlivingston/bot-sessions/issues/357)).
- Guard asks before each `bot-sessions` command that approves a plan or opens or closes a session ([#372](https://github.com/joshwlivingston/bot-sessions/issues/372)).
- `bot-sessions build N` and `bot-sessions review N`, run inside issue N's session, open the next session and close the session that ran them ([#373](https://github.com/joshwlivingston/bot-sessions/issues/373)).
- Each session shows the command that opens the next step and runs it after guard's prompt ([#374](https://github.com/joshwlivingston/bot-sessions/issues/374)).

### Fixes

- `bot-sessions start` in a repository whose `origin` lacks commits says that the first commit must be pushed to `origin` ([#118](https://github.com/joshwlivingston/bot-sessions/issues/118)).
- `bot-sessions status --watch` clears old frames from the scrollback when the view is taller than the window ([#121](https://github.com/joshwlivingston/bot-sessions/issues/121)).
- Sessions end with the `bot-sessions` command that opens the next session ([#129](https://github.com/joshwlivingston/bot-sessions/issues/129)).
- A build session's last message says that the work is done and names the next command ([#164](https://github.com/joshwlivingston/bot-sessions/issues/164)).
- `bot-sessions end` closes a session whose own shell commands work in its worktree ([#223](https://github.com/joshwlivingston/bot-sessions/issues/223)).
- PowerShell completion in Windows PowerShell 5.1 prints only the completions ([#238](https://github.com/joshwlivingston/bot-sessions/issues/238)).
- Completion requests leave flag errors out of stderr ([#243](https://github.com/joshwlivingston/bot-sessions/issues/243)).
- Draft sessions ask the maintainer each question about behavior before filing the issue ([#273](https://github.com/joshwlivingston/bot-sessions/issues/273)).
- The help tests for `approve` and `merge` cover the Global Flags section ([#287](https://github.com/joshwlivingston/bot-sessions/issues/287)).
- Every issue lists acceptance criteria, and the rules drop the exemption ([#288](https://github.com/joshwlivingston/bot-sessions/issues/288)).
- Plan sessions leave the pull request's title and body out of the plan ([#292](https://github.com/joshwlivingston/bot-sessions/issues/292)).
- A printed `bot-sessions` command repeats the `-C` value that the maintainer typed ([#294](https://github.com/joshwlivingston/bot-sessions/issues/294)).
- `TestRulesOpenThePullRequestOnce` reads the rules section that holds `gh pr create` ([#304](https://github.com/joshwlivingston/bot-sessions/issues/304)).
- `TestOptInHooksDoNothingWithoutBotSessions` runs Git Bash on Windows ([#307](https://github.com/joshwlivingston/bot-sessions/issues/307)).
- A roborev job that failed without a review blocks the turn until a later job reviews the same commit, or until `bot-sessions review-gate --skip <id>` skips it ([#355](https://github.com/joshwlivingston/bot-sessions/issues/355)).
- Guard asks before `bot-sessions merge` when `-C` comes first ([#369](https://github.com/joshwlivingston/bot-sessions/issues/369)).
- A review session that commits fixes runs `bot-sessions restart N`, and a new review session reviews the fixed branch ([#381](https://github.com/joshwlivingston/bot-sessions/issues/381)).
- The root package's tests compile ([#384](https://github.com/joshwlivingston/bot-sessions/issues/384)).

### Documentation

- The issue checklist includes the search for duplicate issues and the check for a parent and blockers ([#217](https://github.com/joshwlivingston/bot-sessions/issues/217)).
- The changelog lists breaking changes under "Breaking changes", before every other heading ([#237](https://github.com/joshwlivingston/bot-sessions/issues/237)).
- The shared rules say when a session runs tests and builds ([#296](https://github.com/joshwlivingston/bot-sessions/issues/296)).
- The README shows a diagram and one command per step, and a rule keeps it that short ([#306](https://github.com/joshwlivingston/bot-sessions/issues/306)).
- One draft session drafts and files a set of linked issues ([#316](https://github.com/joshwlivingston/bot-sessions/issues/316)).
- Sessions run no builds or tests on the maintainer's machine, and tests run in the scheduled run on `main` ([#317](https://github.com/joshwlivingston/bot-sessions/issues/317)).
- The rules files follow the writing rules they state ([#341](https://github.com/joshwlivingston/bot-sessions/issues/341)).
- Command help text follows the writing rules ([#342](https://github.com/joshwlivingston/bot-sessions/issues/342)).
- The README explains N and calls bot-sessions a command-line program ([#343](https://github.com/joshwlivingston/bot-sessions/issues/343)).
- Code comments follow the writing rules ([#344](https://github.com/joshwlivingston/bot-sessions/issues/344)).
- The release skill uses the rules' wording ([#345](https://github.com/joshwlivingston/bot-sessions/issues/345)).
- The `bot-sessions doctor` opt-in warning follows the writing rules ([#346](https://github.com/joshwlivingston/bot-sessions/issues/346)).
- The `bot-sessions prune` summary avoids "the ___ of the ___" wording ([#348](https://github.com/joshwlivingston/bot-sessions/issues/348)).
- The README shows the workflow as a diagram, and the README rule requires it ([#356](https://github.com/joshwlivingston/bot-sessions/issues/356)).
- The README diagram shows the whole workflow cycle ([#366](https://github.com/joshwlivingston/bot-sessions/issues/366)).
- The rules show each next-step command with `-C` and the current command names ([#371](https://github.com/joshwlivingston/bot-sessions/issues/371)).
- The README diagram shows that a finding can come from any session or from CI ([#383](https://github.com/joshwlivingston/bot-sessions/issues/383)).

### CI

- The full test suite runs on `main` every 30 minutes ([#314](https://github.com/joshwlivingston/bot-sessions/issues/314)).

### Other

- `internal/claude` holds Claude Code's flags, settings, hook formats and transcript reading ([#328](https://github.com/joshwlivingston/bot-sessions/issues/328)).
- The gh, git and roborev adapters hold every call to their programs and parse their output ([#329](https://github.com/joshwlivingston/bot-sessions/issues/329)).
- `internal/runner` opens, finds and ends sessions through one session-runner interface ([#331](https://github.com/joshwlivingston/bot-sessions/issues/331)).
- The git, gh, roborev and claude adapter packages start their programs, and a test fails when other code starts one ([#335](https://github.com/joshwlivingston/bot-sessions/issues/335)).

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
