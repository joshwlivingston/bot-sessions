# Changelog

## Unreleased

### Features

- Install a pre-release or a chosen version with the install scripts ([#77](https://github.com/joshwlivingston/bot-sessions/issues/77)).
- Start a session for every ready issue with one command ([#82](https://github.com/joshwlivingston/bot-sessions/issues/82)).
- Make the full text of a GitHub write readable before approving it ([#83](https://github.com/joshwlivingston/bot-sessions/issues/83)).
- Document installing from main, and warn in doctor when several bot-sessions binaries are on PATH ([#92](https://github.com/joshwlivingston/bot-sessions/issues/92)).

### Fixes

- bot-sessions status lists an issue as ready when its body or plan names an open dependency ([#81](https://github.com/joshwlivingston/bot-sessions/issues/81)).
- bot-sessions end leaves the session listed under Remote sessions on Windows ([#85](https://github.com/joshwlivingston/bot-sessions/issues/85)).

## v0.1.0-alpha

### Features

- Adopt a repository with bot-sessions init ([#2](https://github.com/joshwlivingston/bot-sessions/issues/2)).
- Update shared rules with bot-sessions sync ([#3](https://github.com/joshwlivingston/bot-sessions/issues/3)).
- Check a repository with bot-sessions check ([#4](https://github.com/joshwlivingston/bot-sessions/issues/4)).
- Open plan and execute sessions with bot-sessions launch ([#5](https://github.com/joshwlivingston/bot-sessions/issues/5)).
- Keep local edits to the shared rules through sync ([#8](https://github.com/joshwlivingston/bot-sessions/issues/8)).
- Install the bot-sessions check as a pre-commit hook ([#10](https://github.com/joshwlivingston/bot-sessions/issues/10)).
- Add the bot-sessions check to GitHub Actions ([#12](https://github.com/joshwlivingston/bot-sessions/issues/12)).
- Show what is planned, executing and ready next in a repository ([#17](https://github.com/joshwlivingston/bot-sessions/issues/17)).
- Report missing or signed-out tools before a command runs ([#24](https://github.com/joshwlivingston/bot-sessions/issues/24)).
- Keep the bot-sessions status view open and refreshing ([#32](https://github.com/joshwlivingston/bot-sessions/issues/32)).
- Track and clean up the sessions that bot-sessions starts ([#35](https://github.com/joshwlivingston/bot-sessions/issues/35)).
- Wait for the last roborev review before the execute session's hand-over ([#61](https://github.com/joshwlivingston/bot-sessions/issues/61)).
- Require approval in a permission prompt before sessions write to GitHub ([#63](https://github.com/joshwlivingston/bot-sessions/issues/63)).

### Fixes

- Mark the pre-commit hook executable when adopting from Windows ([#9](https://github.com/joshwlivingston/bot-sessions/issues/9)).
- Rewrite AGENTS.md without risking its text on a failed write ([#14](https://github.com/joshwlivingston/bot-sessions/issues/14)).
- Remove "here" from the This project section that bot-sessions writes ([#27](https://github.com/joshwlivingston/bot-sessions/issues/27)).
- Plan sessions in a worktree save the plan file inside the worktree ([#38](https://github.com/joshwlivingston/bot-sessions/issues/38)).
- bot-sessions fails in a bare repository with linked worktrees ([#39](https://github.com/joshwlivingston/bot-sessions/issues/39)).
- bot-sessions status skips the tool check that other commands run ([#50](https://github.com/joshwlivingston/bot-sessions/issues/50)).
- sync replaces local edits in the rules block without a warning ([#55](https://github.com/joshwlivingston/bot-sessions/issues/55)).
- Tests fail on Linux and block the release workflow ([#69](https://github.com/joshwlivingston/bot-sessions/issues/69)).

### Documentation

- Send AGENTS.md changes through issues and pull requests ([#7](https://github.com/joshwlivingston/bot-sessions/issues/7)).
- Add a README ([#19](https://github.com/joshwlivingston/bot-sessions/issues/19)).
- Adopt the shared rules in this repository's AGENTS.md ([#26](https://github.com/joshwlivingston/bot-sessions/issues/26)).
- Organize the README around what a person does with bot-sessions ([#29](https://github.com/joshwlivingston/bot-sessions/issues/29)).
- Hand over git and gh commands that work from any folder and branch ([#42](https://github.com/joshwlivingston/bot-sessions/issues/42)).
- Open the pull request once, when the work is done ([#48](https://github.com/joshwlivingston/bot-sessions/issues/48)).
- Simplify the README to install, init and the issue loop ([#49](https://github.com/joshwlivingston/bot-sessions/issues/49)).

### CI

- Release binaries with GoReleaser ([#6](https://github.com/joshwlivingston/bot-sessions/issues/6)).
- Publish -dev tags as pre-releases ([#18](https://github.com/joshwlivingston/bot-sessions/issues/18)).
- Tagging a release fails unless rules.md was copied by hand ([#57](https://github.com/joshwlivingston/bot-sessions/issues/57)).
- Release workflow warns about Node 20 actions and a missing Go cache file ([#58](https://github.com/joshwlivingston/bot-sessions/issues/58)).
