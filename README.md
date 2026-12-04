# bot-sessions

bot-sessions adds shared agent rules to a repository's `AGENTS.md` and keeps them current. The rules have a coding agent handle each issue in three separate sessions: issue, plan and execute.

## Install

Download a release from the [releases page](https://github.com/joshwlivingston/bot-sessions/releases). Replace `0.1.0` in the commands with the latest version.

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

## License

bot-sessions uses the [MIT License](LICENSE).
