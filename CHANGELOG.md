# Changelog

## v0.6.0-alpha

### Breaking changes

- Run an issue's next workflow step with `bot-sessions N` and remove `continue` ([#502](https://github.com/joshwlivingston/bot-sessions/issues/502)).
- Move issue filing back to `bot-sessions` issue and remove issue create and issue draft ([#565](https://github.com/joshwlivingston/bot-sessions/issues/565)).
- Choose a workflow provider and a roborev reviewer provider ([#577](https://github.com/joshwlivingston/bot-sessions/issues/577)).
- Require a rendered plan form before starting a build ([#613](https://github.com/joshwlivingston/bot-sessions/issues/613)).
- Use “agent” consistently for Claude Code and Codex CLI sessions ([#629](https://github.com/joshwlivingston/bot-sessions/issues/629)).
- Approve protected `bot-sessions` commands through an MCP tool instead of parsing shell commands ([#681](https://github.com/joshwlivingston/bot-sessions/issues/681)).
- Move starting over from restart --fresh to its own command, `bot-sessions` replan ([#702](https://github.com/joshwlivingston/bot-sessions/issues/702)).
- `bot-sessions` test --draft fails to start its draft session when the test output is long ([#719](https://github.com/joshwlivingston/bot-sessions/issues/719)).

### Features

- Cut a release in any repository with `bot-sessions` release ([#319](https://github.com/joshwlivingston/bot-sessions/issues/319)).
- Report in doctor whether each GitHub token has the recommended access ([#536](https://github.com/joshwlivingston/bot-sessions/issues/536)).
- Help a repository adopt `bot-sessions` with a setup session ([#537](https://github.com/joshwlivingston/bot-sessions/issues/537)).
- Run Claude Code in the session wrapper without an issue or a mode ([#543](https://github.com/joshwlivingston/bot-sessions/issues/543)).
- Submit the pull request at the end of the build session, and review its title and body in the branch review ([#551](https://github.com/joshwlivingston/bot-sessions/issues/551)).
- Name each write access area in doctor's session token warning ([#572](https://github.com/joshwlivingston/bot-sessions/issues/572)).
- Open, track and close Codex CLI sessions ([#578](https://github.com/joshwlivingston/bot-sessions/issues/578)).
- Check that a Codex draft session showed the issue before filing it ([#580](https://github.com/joshwlivingston/bot-sessions/issues/580)).
- Enforce roborev reviews and advance the workflow in Codex sessions ([#581](https://github.com/joshwlivingston/bot-sessions/issues/581)).
- Load `bot-sessions` rules and approvals in Codex sessions opened outside `bot-sessions` ([#582](https://github.com/joshwlivingston/bot-sessions/issues/582)).
- Set up and check a repository with Codex CLI ([#583](https://github.com/joshwlivingston/bot-sessions/issues/583)).
- Apply shared rules and require maintainer approval across providers ([#589](https://github.com/joshwlivingston/bot-sessions/issues/589)).
- Open each session's worktree under .bot-sessions/worktrees ([#594](https://github.com/joshwlivingston/bot-sessions/issues/594)).
- Run a branch build of `bot-sessions` for a protected command in a live session ([#604](https://github.com/joshwlivingston/bot-sessions/issues/604)).
- Report Codex sandbox settings that keep sessions from saving drafts in `bot-sessions doctor` ([#627](https://github.com/joshwlivingston/bot-sessions/issues/627)).
- Auto mode: choose which `bot-sessions` commands need sign-off, per user, repository or command ([#641](https://github.com/joshwlivingston/bot-sessions/issues/641)).
- Show the queue as a table, and print the poller's log with `bot-sessions` queue --log ([#648](https://github.com/joshwlivingston/bot-sessions/issues/648)).
- Check the pull request's CI run and conflicts with main before a review session hands it over ([#653](https://github.com/joshwlivingston/bot-sessions/issues/653)).
- Print only the table from `bot-sessions` queue ([#683](https://github.com/joshwlivingston/bot-sessions/issues/683)).
- Deny build and approve while the chat lacks the plan ([#686](https://github.com/joshwlivingston/bot-sessions/issues/686)).
- Skip a failed or cancelled CI check with `bot-sessions` merge --skip-check ([#688](https://github.com/joshwlivingston/bot-sessions/issues/688)).
- Report a Codex daemon that runs an old `bot-sessions` program in `bot-sessions doctor` ([#693](https://github.com/joshwlivingston/bot-sessions/issues/693)).
- Show the run tool's command on one line in the approval prompt ([#697](https://github.com/joshwlivingston/bot-sessions/issues/697)).
- Name a summary that replaced the draft in the run tool's denial ([#698](https://github.com/joshwlivingston/bot-sessions/issues/698)).
- Treat a deviation that the pull request lists as approved in the branch review ([#704](https://github.com/joshwlivingston/bot-sessions/issues/704)).
- Show a draft in chat and mark it as shown with `bot-sessions` show ([#713](https://github.com/joshwlivingston/bot-sessions/issues/713)).

### Fixes

- Issues and comments from anyone can steer plan and execute sessions in a public repository ([#206](https://github.com/joshwlivingston/bot-sessions/issues/206)).
- Guard learns which `bot-sessions` commands to ask about from the commands instead of its own lists ([#501](https://github.com/joshwlivingston/bot-sessions/issues/501)).
- A plan, build or review session can't end itself after its issue is closed ([#533](https://github.com/joshwlivingston/bot-sessions/issues/533)).
- A draft session's hand-off to plan waits until the maintainer exits the session ([#539](https://github.com/joshwlivingston/bot-sessions/issues/539)).
- Draft sessions run `bot-sessions` issue create without showing the body in chat ([#540](https://github.com/joshwlivingston/bot-sessions/issues/540)).
- Status misses outside changes that the plan stale check finds ([#546](https://github.com/joshwlivingston/bot-sessions/issues/546)).
- Require the pull request's title-and-body review before `bot-sessions` merge ([#554](https://github.com/joshwlivingston/bot-sessions/issues/554)).
- Ten tests fail on `main` at 51ec942 after the ready label and the build-session submit ([#562](https://github.com/joshwlivingston/bot-sessions/issues/562)).
- A draft session can't end without filing an issue ([#569](https://github.com/joshwlivingston/bot-sessions/issues/569)).
- The approval prompt asks before a dry run of the next workflow step ([#587](https://github.com/joshwlivingston/bot-sessions/issues/587)).
- Codex sessions fail to start when `bot-sessions` can't find its required hooks ([#593](https://github.com/joshwlivingston/bot-sessions/issues/593)).
- Codex sessions fail to start because the approval server closes during the MCP handshake ([#600](https://github.com/joshwlivingston/bot-sessions/issues/600)).
- Codex sessions fail to start because the SessionStart rules hook exits with code 1 ([#602](https://github.com/joshwlivingston/bot-sessions/issues/602)).
- Codex turn hooks fail on Windows when the `bot-sessions` path needs quotes ([#603](https://github.com/joshwlivingston/bot-sessions/issues/603)).
- Codex sessions on Windows receive only the first line of their first prompt ([#606](https://github.com/joshwlivingston/bot-sessions/issues/606)).
- The approval broker on macOS treats any file named `bot-sessions` as the wrapper's own file ([#608](https://github.com/joshwlivingston/bot-sessions/issues/608)).
- Check Codex access for issue, plan, and pull request drafts ([#614](https://github.com/joshwlivingston/bot-sessions/issues/614)).
- Apply the same command approval policy in Codex and Claude Code ([#615](https://github.com/joshwlivingston/bot-sessions/issues/615)).
- Run workflow handoff commands in the same turn ([#616](https://github.com/joshwlivingston/bot-sessions/issues/616)).
- Use the same workflow session names in Codex and Claude Code ([#617](https://github.com/joshwlivingston/bot-sessions/issues/617)).
- A Codex session that can't save its drafts leaves the maintainer without a fix ([#626](https://github.com/joshwlivingston/bot-sessions/issues/626)).
- Deny an unshown issue draft on every run, not only the first ([#630](https://github.com/joshwlivingston/bot-sessions/issues/630)).
- The large-range prompt in `bot-sessions` continue reads as a count of sessions to start ([#631](https://github.com/joshwlivingston/bot-sessions/issues/631)).
- review fails when git still lists a deleted worktree on the issue's branch ([#635](https://github.com/joshwlivingston/bot-sessions/issues/635)).
- The large-range prompt in `bot-sessions` continue hides how many sessions it will act on ([#636](https://github.com/joshwlivingston/bot-sessions/issues/636)).
- `bot-sessions` help lets long descriptions spill to the first column ([#640](https://github.com/joshwlivingston/bot-sessions/issues/640)).
- golangci-lint fails the macOS check on the deprecated SYS_PROC_INFO syscall ([#642](https://github.com/joshwlivingston/bot-sessions/issues/642)).
- Protected `bot-sessions` commands fail after approval in a Codex session opened directly ([#644](https://github.com/joshwlivingston/bot-sessions/issues/644)).
- Codex sessions fail to start on Windows because the hook flags exceed the cmd.exe command-line limit ([#647](https://github.com/joshwlivingston/bot-sessions/issues/647)).
- The CI run on `main` at 285a776 fails on Linux, macOS and Windows ([#654](https://github.com/joshwlivingston/bot-sessions/issues/654)).
- A failed Codex draft start leaves its worktree when the sandbox setup helper outlives the probe ([#655](https://github.com/joshwlivingston/bot-sessions/issues/655)).
- `bot-sessions end` inside a ready session hands off that session when the command names only other sessions ([#656](https://github.com/joshwlivingston/bot-sessions/issues/656)).
- The queue merges a pull request whose review predates its blocker ([#658](https://github.com/joshwlivingston/bot-sessions/issues/658)).
- Codex hook error compares the required rules hook with a different rules hook ([#660](https://github.com/joshwlivingston/bot-sessions/issues/660)).
- Codex sessions fail to start on Windows when TEMP points at C:\WINDOWS\TEMP ([#667](https://github.com/joshwlivingston/bot-sessions/issues/667)).
- Codex app server and sandbox check still start through cmd.exe on Windows ([#669](https://github.com/joshwlivingston/bot-sessions/issues/669)).
- TestDirectBroker fails on Windows in CI on `main` ([#674](https://github.com/joshwlivingston/bot-sessions/issues/674)).
- Tree.End leaves orphan processes running on Windows ([#675](https://github.com/joshwlivingston/bot-sessions/issues/675)).
- `bot-sessions status` shows auto mode notes on every issue ([#682](https://github.com/joshwlivingston/bot-sessions/issues/682)).
- Report an auto file's error in `bot-sessions doctor` and the approval prompt ([#687](https://github.com/joshwlivingston/bot-sessions/issues/687)).
- Run automatically protected commands that the auto file lists, even when their draft is missing from the chat ([#696](https://github.com/joshwlivingston/bot-sessions/issues/696)).
- `bot-sessions` queue fails after approval through the run tool ([#703](https://github.com/joshwlivingston/bot-sessions/issues/703)).
- `bot-sessions` queue --all queues nothing after approval through the run tool ([#705](https://github.com/joshwlivingston/bot-sessions/issues/705)).
- `bot-sessions` show refuses plans, so agents paste them by hand ([#715](https://github.com/joshwlivingston/bot-sessions/issues/715)).
- `bot-sessions` show sends its draft to Claude Code as prefixed, unrendered lines ([#716](https://github.com/joshwlivingston/bot-sessions/issues/716)).
- The run tool denies a plan that the chat shows when Claude Code writes it to the transcript late ([#721](https://github.com/joshwlivingston/bot-sessions/issues/721)).
- The run tool's denial of `bot-sessions` submit leaves out why plans/N.pr.md can't be used ([#722](https://github.com/joshwlivingston/bot-sessions/issues/722)).
- `bot-sessions` draft refuses in a session started from the Claude app ([#725](https://github.com/joshwlivingston/bot-sessions/issues/725)).
- The CI run on `main` at cb92f4a fails on Linux, macOS and Windows ([#726](https://github.com/joshwlivingston/bot-sessions/issues/726)).
- The CI run on `main` at fa40883 fails on Linux and Windows ([#729](https://github.com/joshwlivingston/bot-sessions/issues/729)).

### Documentation

- Require Problem, Desired outcome and Acceptance criteria headings in every issue body ([#538](https://github.com/joshwlivingston/bot-sessions/issues/538)).
- Describe the README diagram in the README rule without listing its nodes and arrows ([#555](https://github.com/joshwlivingston/bot-sessions/issues/555)).
- Remove the paid model call rule from AGENTS.md ([#591](https://github.com/joshwlivingston/bot-sessions/issues/591)).
- Open plan sessions for a new issue's blockers, and queue the issue, when a draft session files a blocked issue ([#645](https://github.com/joshwlivingston/bot-sessions/issues/645)).

### Refactoring

- Put the Claude Code and Codex CLI differences behind one provider interface ([#595](https://github.com/joshwlivingston/bot-sessions/issues/595)).

### CI

- Test on macOS and against the latest git and gh releases ([#72](https://github.com/joshwlivingston/bot-sessions/issues/72)).
- Run CI on each push to main and each pull request instead of on a schedule ([#549](https://github.com/joshwlivingston/bot-sessions/issues/549)).
- Remove the real-gh check from the latest-tools CI job ([#677](https://github.com/joshwlivingston/bot-sessions/issues/677)).
- Run the macOS CI jobs only outside pull requests ([#709](https://github.com/joshwlivingston/bot-sessions/issues/709)).

## v0.5.0-alpha

### Breaking changes

- Every command that takes issue numbers accepts issue and pull request numbers, ranges and `--all`, and shows a checkbox picker when it gets none. `status --around` uses `-A`, because `-a` means `--all`. Replace `status -a` with `status -A` in your commands and scripts ([#409](https://github.com/joshwlivingston/bot-sessions/issues/409)).
- `bot-sessions continue N` runs issue N's next workflow step, and `bot-sessions start` is gone. Replace `bot-sessions start` with `bot-sessions continue` in your commands and scripts ([#481](https://github.com/joshwlivingston/bot-sessions/issues/481)).
- The hook that asks before each bot-sessions command is `bot-sessions approval`, and `bot-sessions guard` is gone. Run `bot-sessions opt-in` in each repository whose `.claude/settings.json` still names `bot-sessions guard` ([#485](https://github.com/joshwlivingston/bot-sessions/issues/485)).

### Features

- `bot-sessions submit N` pushes issue N's branch and opens or updates its pull request from the draft in `plans/N.pr.md` ([#482](https://github.com/joshwlivingston/bot-sessions/issues/482)).
- A session's `gh` and `git push` commands run without a prompt from bot-sessions, and the session's token decides which writes GitHub accepts. bot-sessions runs its own GitHub calls with the token in `BOT_SESSIONS_GH_TOKEN` ([#484](https://github.com/joshwlivingston/bot-sessions/issues/484)).
- Commands that open Claude Code sessions accept `--claude-args`, and `review-branch` accepts `--roborev-args`. Each flag passes its words, such as a model, to that tool for one run ([#490](https://github.com/joshwlivingston/bot-sessions/issues/490)).
- `bot-sessions queue N` adds blocked issues to a queue, and a background poller opens each issue's next step after its blockers and sub-issues close ([#499](https://github.com/joshwlivingston/bot-sessions/issues/499)).
- `bot-sessions queue --refresh` runs the poller's check at once, in the terminal ([#512](https://github.com/joshwlivingston/bot-sessions/issues/512)).
- `bot-sessions queue --interval <duration>` sets how long the queue's poller waits between its checks of GitHub. The poller waits 5 minutes when the queue lacks an interval ([#513](https://github.com/joshwlivingston/bot-sessions/issues/513)).

### Fixes

- `bot-sessions review N` refuses to open a session in a worktree whose build session is still starting ([#320](https://github.com/joshwlivingston/bot-sessions/issues/320)).
- A session that fails to start shows its error in `bot-sessions sessions` and `bot-sessions status`, and `review` and `restart` replace it at once ([#483](https://github.com/joshwlivingston/bot-sessions/issues/483)).
- Package main declares `reviewIssues` once, and bot-sessions compiles ([#488](https://github.com/joshwlivingston/bot-sessions/issues/488)).
- When an earlier command in the same line changes a body file with `cp`, `mv`, `sed -i` or `git checkout`, the approval hook treats the file's text as unknown and denies the command instead of showing the file's old text ([#495](https://github.com/joshwlivingston/bot-sessions/issues/495)).
- Package main declares `detachedProcess` once, and bot-sessions compiles on Windows ([#505](https://github.com/joshwlivingston/bot-sessions/issues/505)).
- On Windows, the queue's poller runs on a hidden console and opens no console windows ([#514](https://github.com/joshwlivingston/bot-sessions/issues/514)).

### Documentation

- The review session saves the pull request's title and body in `plans/N.pr.md` and ends with `bot-sessions submit N` for the maintainer to run. "Who does what" is the one rule that says who pushes ([#339](https://github.com/joshwlivingston/bot-sessions/issues/339)).
- The README rule in `AGENTS.md` keeps the README under 100 lines, and the README keeps its badges ([#491](https://github.com/joshwlivingston/bot-sessions/issues/491)).
- The shared rules name `bot-sessions merge N` as the command that merges an issue's pull request ([#504](https://github.com/joshwlivingston/bot-sessions/issues/504)).
- The shared rules have a session run each `gh` write right after it shows the draft in chat. Approval means only the permission prompt before a bot-sessions command ([#507](https://github.com/joshwlivingston/bot-sessions/issues/507)).

### Other

- One `Session` type in `internal/session` holds each workflow step's behavior. Commands, their output and `sessions.json` stay as they are ([#498](https://github.com/joshwlivingston/bot-sessions/issues/498)).

## v0.4.1-alpha

### Features

- On Windows, `bot-sessions prune`, `end` and `start` stop each idle shell in a worktree before they remove it. The error for a process that still blocks the removal names its program, its ID, the program that hosts it and its start time ([#337](https://github.com/joshwlivingston/bot-sessions/issues/337)).
- `bot-sessions draft "<finding>"` opens a draft session, and `bot-sessions issue draft` still works ([#401](https://github.com/joshwlivingston/bot-sessions/issues/401)).
- Commands that take issue numbers accept a range such as `395:400`, alone or next to single numbers ([#402](https://github.com/joshwlivingston/bot-sessions/issues/402)).
- On Windows, when a bot-sessions session blocks a worktree's removal, the error names the session's issue and mode and names `bot-sessions end N`. `end` stops a session that lacks a record ([#435](https://github.com/joshwlivingston/bot-sessions/issues/435)).
- A session closes after its turn only when it is ready and guard marked the approved command as a hand-off. The hand-off commands are `plan`, `start`, `build`, `continue`, `review`, `restart` and `end` ([#441](https://github.com/joshwlivingston/bot-sessions/issues/441)).
- `bot-sessions test` runs a repository's Go tests. `--watch` tests each new commit on a ref, and `--draft` opens a draft session for each failed run ([#454](https://github.com/joshwlivingston/bot-sessions/issues/454)).

### Fixes

- The shared rules have the agent show each write's full title and body in chat, and never say that the permission prompt shows them ([#201](https://github.com/joshwlivingston/bot-sessions/issues/201)).
- Guard's prompt for a GitHub write starts with a warning when the turn's chat lacks the write's title or body ([#225](https://github.com/joshwlivingston/bot-sessions/issues/225)).
- When Claude Code exits in a worktree with unsaved work, the session's wrapper keeps the worktree, prints the work it kept, and exits without asking ([#338](https://github.com/joshwlivingston/bot-sessions/issues/338)).
- The root package's tests read all three of `runWrappedSession`'s results and compile ([#388](https://github.com/joshwlivingston/bot-sessions/issues/388)).
- `runNext` starts `bot-sessions` through an adapter ([#395](https://github.com/joshwlivingston/bot-sessions/issues/395)).
- `runSessionHook` takes the name of Claude Code's `Stop` event from `internal/claude` ([#396](https://github.com/joshwlivingston/bot-sessions/issues/396)).
- `TestEndHandsOffInsideReviewSession` gives `start` a GitHub origin ([#397](https://github.com/joshwlivingston/bot-sessions/issues/397)).
- The usage golden files show `start`'s current help line ([#398](https://github.com/joshwlivingston/bot-sessions/issues/398)).
- `TestRulesOverrideLevels` expects the tests topic with `{baseBranch}` filled in ([#399](https://github.com/joshwlivingston/bot-sessions/issues/399)).
- `TestSessionHookPlan` creates the `plans` folder before it writes a plan ([#400](https://github.com/joshwlivingston/bot-sessions/issues/400)).
- `runSessionHook` takes the name of Claude Code's `UserPromptSubmit` event from `internal/claude`, and `TestClaudeFormats` checks it ([#405](https://github.com/joshwlivingston/bot-sessions/issues/405)).
- Guard's prompt for a gh write adds a warning when the shell expands an argument, or when Windows PowerShell 5.1 passes an argument that holds a double quote ([#406](https://github.com/joshwlivingston/bot-sessions/issues/406)).
- In pwsh 7.3 and later, guard runs a read-only `gh api graphql` query that holds a double quote without asking ([#415](https://github.com/joshwlivingston/bot-sessions/issues/415)).
- Guard reads a PowerShell `@'...'@` here-string or `'...'` string that holds a double quote and a dollar sign as written ([#420](https://github.com/joshwlivingston/bot-sessions/issues/420)).
- Guard reads a single-quoted `-Value` argument that holds a dollar sign as written, for `Set-Content`, `Out-File`, `Add-Content` and `Tee-Object` ([#422](https://github.com/joshwlivingston/bot-sessions/issues/422)).
- Guard's `draftText` literals set the source field ([#427](https://github.com/joshwlivingston/bot-sessions/issues/427)).
- `draftText` literals in `internal/guard` set all three fields ([#428](https://github.com/joshwlivingston/bot-sessions/issues/428)).
- The guard package compiles on `main` ([#429](https://github.com/joshwlivingston/bot-sessions/issues/429)).
- `approve N` and `build N` say that the plan is already saved when `plans/N.md` exists and `plans/N.draft.md` is missing ([#434](https://github.com/joshwlivingston/bot-sessions/issues/434)).
- A second plan session for an issue refuses to start while the first one runs, and the first session's record stays as it is ([#436](https://github.com/joshwlivingston/bot-sessions/issues/436)).
- Guard's shown-draft check finds free text by its flag or field name, in every gh write and `gh api` call ([#438](https://github.com/joshwlivingston/bot-sessions/issues/438)).
- Guard's issue-creation check covers `gh api` writes to a full URL ([#439](https://github.com/joshwlivingston/bot-sessions/issues/439)).
- Guard reads a `gh api` endpoint that follows a grouped short flag such as `-if` ([#440](https://github.com/joshwlivingston/bot-sessions/issues/440)).
- For a full-URL `gh api` endpoint, guard runs the issue-creation check, and its prompt names the repository and the number ([#442](https://github.com/joshwlivingston/bot-sessions/issues/442)).
- Guard's issue-creation check covers GraphQL `createIssue` mutations sent to a full URL ([#445](https://github.com/joshwlivingston/bot-sessions/issues/445)).
- Guard's issue-creation check covers GraphQL `createIssue` mutations sent to `/graphql` ([#455](https://github.com/joshwlivingston/bot-sessions/issues/455)).
- `psArgumentPassing` starts PowerShell through an adapter ([#456](https://github.com/joshwlivingston/bot-sessions/issues/456)).
- On Windows, the session wrapper exits with status 0 after `prune` closes its session, and it ends Claude Code after a hand-off without waiting for Claude Code to exit ([#457](https://github.com/joshwlivingston/bot-sessions/issues/457)).
- Guard's prompt for a `bot-sessions restart` whose arguments fail to parse leaves out the `Session` line ([#466](https://github.com/joshwlivingston/bot-sessions/issues/466)).
- The root package has one function named `runTests`, and its tests build ([#467](https://github.com/joshwlivingston/bot-sessions/issues/467)).
- Guard allows a write whose draft the chat showed. When it can't find the draft, it asks instead of denying the write ([#470](https://github.com/joshwlivingston/bot-sessions/issues/470)).
- `defaultStartDraft` starts `bot-sessions` through an adapter ([#471](https://github.com/joshwlivingston/bot-sessions/issues/471)).
- The usage golden files list the `test` command ([#472](https://github.com/joshwlivingston/bot-sessions/issues/472)).
- `TestTestDraftForFailedRun` compares the draft folder with the path that git prints ([#473](https://github.com/joshwlivingston/bot-sessions/issues/473)).
- `TestGuardCommand` and `TestTestsRunInParallel` expect guard to ask about an unshown draft ([#478](https://github.com/joshwlivingston/bot-sessions/issues/478)).

### CI

- Tests share Git fixtures that are built once, and the tests in each package run in parallel ([#309](https://github.com/joshwlivingston/bot-sessions/issues/309)).
- `gh workflow run test.yml` starts a test run on `main`, and the run tests HEAD when HEAD lacks a result ([#390](https://github.com/joshwlivingston/bot-sessions/issues/390)).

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
