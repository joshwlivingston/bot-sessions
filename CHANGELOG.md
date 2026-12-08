# Changelog

## Unreleased

### Features

- [#77](https://github.com/joshwlivingston/bot-sessions/issues/77) Install a pre-release or a chosen version with the install scripts
- [#82](https://github.com/joshwlivingston/bot-sessions/issues/82) Start a session for every ready issue with one command
- [#83](https://github.com/joshwlivingston/bot-sessions/issues/83) Make the full text of a GitHub write readable before approving it
- [#92](https://github.com/joshwlivingston/bot-sessions/issues/92) Document installing from main, and warn in doctor when several bot-sessions binaries are on PATH

### Fixes

- [#81](https://github.com/joshwlivingston/bot-sessions/issues/81) bot-sessions status lists an issue as ready when its body or plan names an open dependency
- [#85](https://github.com/joshwlivingston/bot-sessions/issues/85) bot-sessions end leaves the session listed under Remote sessions on Windows

## v0.1.0-alpha

### Features

- [#2](https://github.com/joshwlivingston/bot-sessions/issues/2) Adopt a repository with bot-sessions init
- [#3](https://github.com/joshwlivingston/bot-sessions/issues/3) Update shared rules with bot-sessions sync
- [#4](https://github.com/joshwlivingston/bot-sessions/issues/4) Check a repository with bot-sessions check
- [#5](https://github.com/joshwlivingston/bot-sessions/issues/5) Open plan and execute sessions with bot-sessions launch
- [#8](https://github.com/joshwlivingston/bot-sessions/issues/8) Keep local edits to the shared rules through sync
- [#10](https://github.com/joshwlivingston/bot-sessions/issues/10) Install the bot-sessions check as a pre-commit hook
- [#12](https://github.com/joshwlivingston/bot-sessions/issues/12) Add the bot-sessions check to GitHub Actions
- [#17](https://github.com/joshwlivingston/bot-sessions/issues/17) Show what is planned, executing and ready next in a repository
- [#24](https://github.com/joshwlivingston/bot-sessions/issues/24) Report missing or signed-out tools before a command runs
- [#32](https://github.com/joshwlivingston/bot-sessions/issues/32) Keep the bot-sessions status view open and refreshing
- [#35](https://github.com/joshwlivingston/bot-sessions/issues/35) Track and clean up the sessions that bot-sessions starts
- [#61](https://github.com/joshwlivingston/bot-sessions/issues/61) Wait for the last roborev review before the execute session's hand-over
- [#63](https://github.com/joshwlivingston/bot-sessions/issues/63) Require approval in a permission prompt before sessions write to GitHub

### Fixes

- [#9](https://github.com/joshwlivingston/bot-sessions/issues/9) Mark the pre-commit hook executable when adopting from Windows
- [#14](https://github.com/joshwlivingston/bot-sessions/issues/14) Rewrite AGENTS.md without risking its text on a failed write
- [#27](https://github.com/joshwlivingston/bot-sessions/issues/27) Remove "here" from the This project section that bot-sessions writes
- [#38](https://github.com/joshwlivingston/bot-sessions/issues/38) Plan sessions in a worktree save the plan file inside the worktree
- [#39](https://github.com/joshwlivingston/bot-sessions/issues/39) bot-sessions fails in a bare repository with linked worktrees
- [#50](https://github.com/joshwlivingston/bot-sessions/issues/50) bot-sessions status skips the tool check that other commands run
- [#55](https://github.com/joshwlivingston/bot-sessions/issues/55) sync replaces local edits in the rules block without a warning
- [#69](https://github.com/joshwlivingston/bot-sessions/issues/69) Tests fail on Linux and block the release workflow

### Documentation

- [#7](https://github.com/joshwlivingston/bot-sessions/issues/7) Send AGENTS.md changes through issues and pull requests
- [#19](https://github.com/joshwlivingston/bot-sessions/issues/19) Add a README
- [#26](https://github.com/joshwlivingston/bot-sessions/issues/26) Adopt the shared rules in this repository's AGENTS.md
- [#29](https://github.com/joshwlivingston/bot-sessions/issues/29) Organize the README around what a person does with bot-sessions
- [#42](https://github.com/joshwlivingston/bot-sessions/issues/42) Hand over git and gh commands that work from any folder and branch
- [#48](https://github.com/joshwlivingston/bot-sessions/issues/48) Open the pull request once, when the work is done
- [#49](https://github.com/joshwlivingston/bot-sessions/issues/49) Simplify the README to install, init and the issue loop

### CI

- [#6](https://github.com/joshwlivingston/bot-sessions/issues/6) Release binaries with GoReleaser
- [#18](https://github.com/joshwlivingston/bot-sessions/issues/18) Publish -dev tags as pre-releases
- [#57](https://github.com/joshwlivingston/bot-sessions/issues/57) Tagging a release fails unless rules.md was copied by hand
- [#58](https://github.com/joshwlivingston/bot-sessions/issues/58) Release workflow warns about Node 20 actions and a missing Go cache file
