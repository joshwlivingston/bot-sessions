# Changelog

## Unreleased

### Features

- Install a pre-release or a chosen version with the install scripts ([#77](https://github.com/joshwlivingston/bot-sessions/issues/77)).
- Start a session for every ready issue with one command ([#82](https://github.com/joshwlivingston/bot-sessions/issues/82)).
- Make the full text of a GitHub write readable before approving it ([#83](https://github.com/joshwlivingston/bot-sessions/issues/83)).
- Document installing from main, and warn in doctor when several `bot-sessions` binaries are on PATH ([#92](https://github.com/joshwlivingston/bot-sessions/issues/92)).

### Fixes

- `bot-sessions status` lists an issue as ready when its body or plan names an open dependency ([#81](https://github.com/joshwlivingston/bot-sessions/issues/81)).
- `bot-sessions end` leaves the session listed under Remote sessions on Windows ([#85](https://github.com/joshwlivingston/bot-sessions/issues/85)).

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
