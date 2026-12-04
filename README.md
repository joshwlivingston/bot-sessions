# bot-sessions

bot-sessions adds shared agent rules to a repository's `AGENTS.md` and keeps them current. The rules have a coding agent handle each issue in three separate sessions: issue, plan and execute.

## Install

Find the latest version on the [releases page](https://github.com/joshwlivingston/bot-sessions/releases). Replace `0.1.0` in the commands with it.

### Linux and macOS

Set `OS` to `linux` or `darwin`. Set `ARCH` to `amd64` or `arm64`.

```sh
VERSION=0.1.0
OS=linux
ARCH=amd64
curl -LO "https://github.com/joshwlivingston/bot-sessions/releases/download/v${VERSION}/bot-sessions_${VERSION}_${OS}_${ARCH}.tar.gz"
tar -xzf "bot-sessions_${VERSION}_${OS}_${ARCH}.tar.gz" bot-sessions
sudo mkdir -p /usr/local/bin
sudo mv bot-sessions /usr/local/bin/
```

On macOS, download with `curl`. macOS blocks the binary if a browser downloaded it.

### Windows

Set `$Arch` to `amd64` or `arm64`. The commands install to `%LOCALAPPDATA%\Programs\bot-sessions` and add it to your user `PATH`.

```powershell
$Version = "0.1.0"
$Arch = "amd64"
$Zip = "bot-sessions_${Version}_windows_${Arch}.zip"
$Dir = "$env:LOCALAPPDATA\Programs\bot-sessions"
Invoke-WebRequest "https://github.com/joshwlivingston/bot-sessions/releases/download/v$Version/$Zip" -OutFile $Zip
Expand-Archive $Zip -DestinationPath $Dir -Force
$UserPath = [Environment]::GetEnvironmentVariable("Path", "User")
if (($UserPath -split ";") -notcontains $Dir) {
    [Environment]::SetEnvironmentVariable("Path", "$UserPath;$Dir", "User")
}
```

Then open a new terminal.

### Check the install

```console
$ bot-sessions --version
v0.1.0
```

## Usage

Run each command at the root of a Git repository.

### init

`init` creates `.bot-sessions.json`, the settings file, and an `AGENTS.md` with the shared rules. If `AGENTS.md` exists, `init` adds the rules to its top.

```console
$ bot-sessions init
created .bot-sessions.json
created AGENTS.md
```

A second run changes nothing:

```console
$ bot-sessions init
already adopted; nothing changed
```

### sync

`sync` replaces the rules in `AGENTS.md` with the installed version's rules. Run it after an upgrade.

```console
$ bot-sessions sync
updated shared rules in AGENTS.md from v0.1.0 to v0.2.0
```

When the rules already match, `sync` changes nothing:

```console
$ bot-sessions sync
shared rules already at v0.2.0; nothing changed
```

### check

`check` exits with status 1 when `AGENTS.md` differs from the shared rules. Use it in CI.

```console
$ bot-sessions check
AGENTS.md matches the bot-sessions v0.2.0 rules
```

`check` prints each difference with its line number:

```console
$ bot-sessions check
AGENTS.md:10: the rules block (version v0.2.0) differs from the bot-sessions v0.2.0 rules: found "- Be brief. Put the point first. Cut filler, hedging and preamble.", want "- Be concise. Put the point first. Cut filler, hedging and preamble."; run bot-sessions sync
```

### start

`start` opens a Claude Code session for each issue number. An issue with a plan file gets an execute session, and an issue without one gets a plan session. `-mode plan` or `-mode execute` sets the mode for every issue.

```console
$ bot-sessions start 12 14
started app/12 (execute): execute 12
started app/14 (plan): plan 14
```

- Each session runs in its own worktree, `.claude/worktrees/issue-N`. `start` runs `git fetch origin` and builds the worktree on origin's default branch.
- `start` refuses a worktree path that already exists, so a session never opens on an old `main`.
- On Windows, every session opens as a tab in one Windows Terminal window named `bot-sessions`. Elsewhere, each session opens as a tmux window. Outside tmux, run `tmux attach -t bot-sessions` to see them.
- When Claude Code exits, its tab closes and its worktree is removed. A worktree with uncommitted changes or unpushed commits stays unless you answer yes.
- Once an issue has a plan file, starting its execute session closes its plan session.

bot-sessions records each session it starts in `bot-sessions/sessions.json` inside the Git directory. Cleanup touches only recorded sessions.

### sessions

`sessions` lists each recorded session with its issue's state and whether its process runs.

```console
$ bot-sessions sessions
ISSUE  MODE     ISSUE STATE  PROCESS  WORKTREE
#12    execute  closed       running  .claude/worktrees/issue-12
#14    plan     open         running  .claude/worktrees/issue-14
```

### prune

`prune` closes the sessions of closed issues and the sessions whose process ended. It ends each session's processes, which closes its tab, and removes its worktree.

```console
$ bot-sessions prune
closing the execute session for #12: the issue is closed
removed /home/you/app/.claude/worktrees/issue-12
```

`prune` asks before it removes uncommitted changes or unpushed commits:

```console
$ bot-sessions prune
closing the execute session for #12: the issue is closed
/home/you/app/.claude/worktrees/issue-12 has uncommitted changes. Remove it anyway? [y/N] n
kept /home/you/app/.claude/worktrees/issue-12
```

### end

`end` closes the recorded sessions of the issues you name, with their tabs and worktrees. It asks first about uncommitted changes and unpushed commits, as `prune` does. Archiving a session in Claude leaves it running, so run `end` after you archive one.

```console
$ bot-sessions end 14
closing the plan session for #14
removed /home/you/app/.claude/worktrees/issue-14
```

### doctor

bot-sessions runs tools it doesn't install: Git, the GitHub CLI (`gh`), roborev, Claude Code, and Windows Terminal (`wt`) on Windows or `tmux` elsewhere. Each command checks the tools it uses before it changes anything, and prints a line with the fix for each problem.

`doctor` lists each tool with its version and the commands that use it. It also shows whether `gh` is signed in and whether roborev reviews the repository.

```console
$ bot-sessions doctor
git (used by add-ci, check, end, init, prune, sessions, start, sync): git version 2.49.0
gh (used by prune, sessions, start): gh version 2.86.0 (2026-01-21), signed in
roborev (used by start): roborev v0.69.0, reviews this repository
claude (used by start): 2.1.332 (Claude Code)
tmux (used by start): tmux 3.5a
```

`doctor` exits with status 1 when a tool is missing or not set up. The line names the command that fixes it on your operating system:

```console
$ bot-sessions doctor
git (used by add-ci, check, end, init, prune, sessions, start, sync): git version 2.49.0
gh (used by prune, sessions, start): gh version 2.86.0 (2026-01-21); gh is signed out; run: gh auth login
roborev (used by start): roborev v0.69.0; roborev does not review this repository; run: roborev init
claude (used by start): claude is not installed; install it with: curl -fsSL https://claude.ai/install.sh | bash
tmux (used by start): tmux 3.5a
```

## License

bot-sessions uses the [MIT License](LICENSE).
