# bot-sessions

bot-sessions writes a block of shared agent rules into a repository's `AGENTS.md` and keeps that block up to date. The rules set up a workflow in which a coding agent files an issue, plans it and executes it in three separate sessions.

## Install

Each release on the [releases page](https://github.com/joshwlivingston/bot-sessions/releases) has an archive for Linux, macOS and Windows, on `amd64` or `arm64`. An archive's name follows the pattern `bot-sessions_<version>_<os>_<arch>.tar.gz`, and the Windows archives end in `.zip`. The version in the name has no leading `v`.

In each set of commands, replace `0.1.0` with the latest version from the releases page.

### Linux and macOS

Set `OS` to `linux` or `darwin` and `ARCH` to `amd64` or `arm64`. The commands download the archive, extract the binary and move it to `/usr/local/bin`:

```sh
VERSION=0.1.0
OS=linux
ARCH=amd64
curl -LO "https://github.com/joshwlivingston/bot-sessions/releases/download/v${VERSION}/bot-sessions_${VERSION}_${OS}_${ARCH}.tar.gz"
tar -xzf "bot-sessions_${VERSION}_${OS}_${ARCH}.tar.gz" bot-sessions
sudo mkdir -p /usr/local/bin
sudo mv bot-sessions /usr/local/bin/
```

On macOS, download the archive with the `curl` command. A browser download marks the file as quarantined, and macOS then blocks the unsigned binary.

### Windows

Set `$Arch` to `amd64` or `arm64`. The PowerShell commands download the zip, extract it into `%LOCALAPPDATA%\Programs\bot-sessions` and add that folder to your user `PATH`:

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

Open a new terminal so that it reads the new `PATH`.

### Check the install

```console
$ bot-sessions --version
v0.1.0
```

## Usage

Run each command at the root of a Git repository.

### init

`init` adopts the repository. It creates `.bot-sessions.json`, the project's settings file, and an `AGENTS.md` that starts with the shared rules. If `AGENTS.md` exists, `init` adds the shared rules to the top of it.

```console
$ bot-sessions init
created .bot-sessions.json
created AGENTS.md
```

A second run leaves the repository as it is:

```console
$ bot-sessions init
already adopted; nothing changed
```

### sync

`sync` replaces the shared rules in `AGENTS.md` with the rules built into the installed version. Run it after you install a new release:

```console
$ bot-sessions sync
updated shared rules in AGENTS.md from v0.1.0 to v0.2.0
```

When the rules already match the installed version, `sync` leaves `AGENTS.md` as it is:

```console
$ bot-sessions sync
shared rules already at v0.2.0; nothing changed
```

### check

`check` compares `AGENTS.md` with the shared rules and exits with status 1 if they differ. You can run it in CI.

```console
$ bot-sessions check
AGENTS.md matches the bot-sessions v0.2.0 rules
```

Each difference is printed as one line with its line number in `AGENTS.md`:

```console
$ bot-sessions check
AGENTS.md:10: the rules block (version v0.2.0) differs from the bot-sessions v0.2.0 rules: found "- Be brief. Put the point first. Cut filler, hedging and preamble.", want "- Be concise. Put the point first. Cut filler, hedging and preamble."; run bot-sessions sync
```

## License

bot-sessions is released under the [MIT License](LICENSE).
