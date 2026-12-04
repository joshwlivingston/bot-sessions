# bot-sessions

A coding agent that files, plans and builds an issue in one chat loses track of the issue's scope. Each repository's agent rules also drift apart from the others' rules.

bot-sessions is for a maintainer who directs Claude Code through GitHub issues and pull requests. It adds shared rules to a repository's `AGENTS.md`, opens a separate session for each step of an issue (issue, plan and execute), and checks that the rules stay current.

## Install

Download the binary for your system from the [releases page](https://github.com/joshwlivingston/bot-sessions/releases). Replace `0.1.0` in the commands with the latest version.

<details>
<summary>Linux and macOS</summary>

Set `OS` to `linux` or `darwin` and `ARCH` to `amd64` or `arm64`. On macOS, download with `curl`, because macOS blocks a binary that a browser downloaded.

```sh
VERSION=0.1.0
OS=linux
ARCH=amd64
curl -LO "https://github.com/joshwlivingston/bot-sessions/releases/download/v${VERSION}/bot-sessions_${VERSION}_${OS}_${ARCH}.tar.gz"
tar -xzf "bot-sessions_${VERSION}_${OS}_${ARCH}.tar.gz" bot-sessions
sudo mkdir -p /usr/local/bin
sudo mv bot-sessions /usr/local/bin/
```

</details>

<details>
<summary>Windows</summary>

Set `$Arch` to `amd64` or `arm64`. The commands install to `%LOCALAPPDATA%\Programs\bot-sessions` and add it to your user `PATH`. Open a new terminal afterward, so it picks up the new `PATH`.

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

</details>

To check the install, run `bot-sessions --version`. It prints the version, such as `v0.1.0`.

## Start using bot-sessions in a repository

1. Run [`doctor`](#doctor) to find missing tools before you start.
2. Run [`init`](#init). In a repository without an `AGENTS.md`, `init` creates one with the shared rules:

    ```console
    $ bot-sessions init
    created .bot-sessions.json
    created AGENTS.md
    ```

    In a repository that already has an `AGENTS.md`, `init` adds the shared rules to the file's top. The repository's own text stays below them:

    ```console
    $ bot-sessions init
    created .bot-sessions.json
    added shared rules to AGENTS.md
    ```

3. Commit `.bot-sessions.json` and `AGENTS.md`.

Write rules that apply only to your repository outside the rules block, which starts at the `<!-- bot-sessions:begin` comment and ends at the `<!-- bot-sessions:end -->` comment. [`sync`](#sync) replaces everything inside the block.

## Run the issue, plan and execute sessions

The shared rules split each issue into three Claude Code sessions. Each session starts fresh and reads only the issue, the plan file and Git. The [Issue, plan, execute](rules.md#issue-plan-execute) section of the rules describes each session.

1. In a Claude Code session, describe the work. The agent drafts an issue, and files it after you approve the title and body.
2. Run [`status`](#status) to see which issues are executing, ready to start or blocked.
3. Run [`start`](#start) with one or more issue numbers. `start` opens a plan session for an issue without a plan file and an execute session for an issue with one.
4. In the plan session, approve the plan. The agent saves it as `plans/N.md`, where N is the issue's number.
5. Run `start` again for that issue. In the execute session, the agent commits on a branch and asks you to push it. You push and merge.

## Take a new release of the rules

1. [Install](#install) the new release.
2. Run [`sync`](#sync) in each repository:

    ```console
    $ bot-sessions sync
    updated shared rules in AGENTS.md from v0.1.0 to v0.2.0
    ```

3. Commit `AGENTS.md`.

## Check a repository on every commit and in CI

[`check`](#check) fails when `AGENTS.md` differs from the shared rules of the installed version.

### On every commit

Run [`add-hook`](#add-hook) to run `bot-sessions check` before each commit:

```console
$ bot-sessions add-hook
created .git/hooks/pre-commit
```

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

### In CI

Run [`add-ci`](#add-ci) to add a GitHub Actions workflow, then commit it:

```console
$ bot-sessions add-ci
created .github/workflows/bot-sessions.yml
```

## Commands

Each command works from any folder inside a Git repository and acts on the whole repository.

### add-ci

`add-ci` creates `.github/workflows/bot-sessions.yml`. On each push and pull request, the workflow installs the bot-sessions version that `AGENTS.md` names and runs `bot-sessions check`.

### add-hook

`add-hook` adds `bot-sessions check` to the repository's pre-commit hook, in the folder Git runs hooks from. A commit then fails when `AGENTS.md` differs from the shared rules. On a machine without bot-sessions, the hook prints a warning and lets the commit through.

If a `sh` or `bash` pre-commit hook exists, `add-hook` adds the check to its top and keeps the hook's own commands. It refuses a hook in any other language. Add the check to that hook by hand. It also refuses a hook that isn't executable, because Git skips that hook.

A second run changes nothing:

```console
$ bot-sessions add-hook
.git/hooks/pre-commit already runs bot-sessions check; nothing changed
```

### init

`init` creates `.bot-sessions.json`, the settings file, and adds the shared rules to `AGENTS.md`. [Start using bot-sessions in a repository](#start-using-bot-sessions-in-a-repository) shows its output with and without an existing `AGENTS.md`.

`.bot-sessions.json` holds the prompts that `start` sends and the plan file's path:

```json
{
  "planPrompt": "plan {n}",
  "executePrompt": "execute {n}",
  "planFile": "plans/{n}.md"
}
```

A second run changes nothing:

```console
$ bot-sessions init
already adopted; nothing changed
```

### check

`check` exits with status 1 when `AGENTS.md` differs from the shared rules.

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

### start

`start N...` opens one Claude Code session for each issue number. Each session runs the plan prompt when the issue's plan file is missing and the execute prompt when the file exists. `-mode plan` or `-mode execute` uses that mode for every issue.

On Windows, each session opens in a new Windows Terminal tab. Elsewhere, each session opens in a tmux window. Outside tmux, the windows go in a detached tmux session named `bot-sessions`:

```console
$ bot-sessions start 12 14
started myrepo/12 (execute): execute 12
started myrepo/14 (plan): plan 14
to see the sessions, run: tmux attach -t bot-sessions
```

When the plan folder is missing, `start` creates it and adds it to `.gitignore`.

### status

`status` reads the repository's open issues and pull requests from GitHub, and the plan files from disk. It groups the issues by when they can start:

```console
$ bot-sessions status
Executing
  #2  Show what is planned, executing and ready next in…  PR #6
Ready now
  #4  Read the convention file                            planned
  #5  Release binaries                                    unplanned
After wave 1
  #3  Open sessions                                       blocked by #4
```

An issue is executing when it has an open pull request or an execute session in one of the repository's worktrees. `-md` prints the groups as Markdown.

### sync

`sync` replaces the rules in `AGENTS.md` with the installed version's rules. When the rules already match, `sync` changes nothing:

```console
$ bot-sessions sync
shared rules already at v0.2.0; nothing changed
```

## License

bot-sessions uses the [MIT License](LICENSE).
