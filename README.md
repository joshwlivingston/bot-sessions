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

### doctor

bot-sessions runs tools it doesn't install: Git, the GitHub CLI (`gh`), roborev, Claude Code, and Windows Terminal (`wt`) on Windows or `tmux` elsewhere. Each command checks the tools it uses before it changes anything, and prints a line with the fix for each problem.

`doctor` lists each tool with its version and the commands that use it. It also shows whether `gh` is signed in and whether roborev reviews the repository.

```console
$ bot-sessions doctor
git (used by add-ci, add-hook, check, init, start, sync): git version 2.49.0
gh (used by start): gh version 2.86.0 (2026-01-21), signed in
roborev (used by start): roborev v0.69.0, reviews this repository
claude (used by start): 2.1.332 (Claude Code)
tmux (used by start): tmux 3.5a
```

`doctor` exits with status 1 when a tool is missing or not set up. The line names the command that fixes it on your operating system:

```console
$ bot-sessions doctor
git (used by add-ci, add-hook, check, init, start, sync): git version 2.49.0
gh (used by start): gh version 2.86.0 (2026-01-21); gh is signed out; run: gh auth login
roborev (used by start): roborev v0.69.0; roborev does not review this repository; run: roborev init
claude (used by start): claude is not installed; install it with: curl -fsSL https://claude.ai/install.sh | bash
tmux (used by start): tmux 3.5a
```

### add-hook

`add-hook` adds `bot-sessions check` to the repository's pre-commit hook, in the folder Git runs hooks from. A commit then fails when `AGENTS.md` differs from the shared rules. On a machine without bot-sessions, the hook prints a warning and lets the commit through.

```console
$ bot-sessions add-hook
created .git/hooks/pre-commit
```

When `core.hooksPath` points to a folder the repository tracks, such as `.githooks`, `add-hook` records the hook in Git's index as executable, whether it creates the hook or finds one Git doesn't track yet. Commit it with `git add` and `git commit`. Every clone that sets `core.hooksPath` to the same folder then runs the hook, including when it was created on Windows.

If a `sh` or `bash` pre-commit hook exists, `add-hook` adds the check to its top and keeps the hook's own commands. It refuses a hook in any other language. Add the check to that hook by hand. It also refuses a hook that isn't executable, because Git skips that hook. It refuses a hook that Git tracks without the executable bit too, because every other clone skips that hook.

A second run changes nothing:

```console
$ bot-sessions add-hook
.git/hooks/pre-commit already runs bot-sessions check; nothing changed
```

### Hook managers

A repository that uses a hook manager runs the check from the manager's configuration instead of `add-hook`. Each setup runs the same command as the hook.

With [husky](https://typicode.github.io/husky/), add this line to `.husky/pre-commit`:

```sh
if command -v bot-sessions >/dev/null 2>&1; then bot-sessions check || exit 1; else echo "bot-sessions is not installed; skipping bot-sessions check" >&2; fi
```

With [pre-commit](https://pre-commit.com/), add a local hook to `.pre-commit-config.yaml`:

```yaml
repos:
  - repo: local
    hooks:
      - id: bot-sessions
        name: bot-sessions check
        language: system
        entry: sh -c 'if command -v bot-sessions >/dev/null 2>&1; then bot-sessions check || exit 1; else echo "bot-sessions is not installed; skipping bot-sessions check" >&2; fi'
        pass_filenames: false
        always_run: true
```

With [lefthook](https://lefthook.dev/), add a command to `lefthook.yml`:

```yaml
pre-commit:
  commands:
    bot-sessions:
      run: if command -v bot-sessions >/dev/null 2>&1; then bot-sessions check || exit 1; else echo "bot-sessions is not installed; skipping bot-sessions check" >&2; fi
```

## License

bot-sessions uses the [MIT License](LICENSE).
