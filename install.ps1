# Installs the newest bot-sessions release on Windows.
# Usage: irm https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.ps1 | iex
# To install a named release, such as a pre-release, pass its tag:
#   & ([scriptblock]::Create((irm https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.ps1))) v0.1.0-alpha

# The script block keeps settings, variables and functions out of the
# caller's session, because iex runs the script in that session. The param
# block sits inside the script block because at the top of the script it would
# overwrite a $Version variable in the caller's session under iex.
& {
    param([string]$Version)

    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue'

    function Stop-Install($message) {
        throw "bot-sessions install: $message"
    }

    # <releases>/latest skips pre-releases. The release feed lists every
    # release, newest first, so its first tag is the newest pre-release.
    function Stop-NoRelease($releases) {
        try {
            $feed = (Invoke-WebRequest -UseBasicParsing -Uri "$releases.atom").Content
        } catch {
            $feed = ''
        }
        if ($feed -notmatch '/releases/tag/([^"/]+)"') { Stop-Install "no release found at $releases" }
        $pre = $Matches[1]
        Stop-Install "$releases has only pre-releases. To install the newest, $pre, run:`n  & ([scriptblock]::Create((irm https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.ps1))) $pre"
    }

    # Windows refuses to overwrite a running exe but lets it be renamed, so
    # the running binary moves aside. Sessions that run from it keep going.
    # The .old suffix keeps moved-aside files off PATH lookup. A unique name
    # lets an install go ahead while an older moved-aside file still runs.
    function Install-Binary($source, $bin) {
        $dir = Split-Path -LiteralPath $bin
        # A file that still runs fails to delete and waits for a later install.
        foreach ($old in Get-ChildItem -LiteralPath $dir -Filter 'bot-sessions.exe.*.old') {
            try { Remove-Item -Force -LiteralPath $old.FullName } catch {}
        }
        $moved = $null
        try {
            if (Test-Path -LiteralPath $bin) {
                $moved = "$bin.$([IO.Path]::GetRandomFileName()).old"
                Rename-Item -LiteralPath $bin -NewName (Split-Path -Leaf $moved)
            }
            Copy-Item -Force -LiteralPath $source -Destination $bin
        } catch {
            $cause = $_.Exception.Message
            # A failed copy can leave a partial file in the binary's place.
            if ($moved -and (Test-Path -LiteralPath $moved)) {
                try {
                    if (Test-Path -LiteralPath $bin) { Remove-Item -Force -LiteralPath $bin }
                    Rename-Item -LiteralPath $moved -NewName (Split-Path -Leaf $bin)
                } catch {}
            }
            Stop-Install "could not replace ${bin}: $cause; close any running bot-sessions and run this again"
        }
        if ($moved) { try { Remove-Item -Force -LiteralPath $moved } catch {} }
    }

    function Install-BotSessions {
        $releases = $env:BOT_SESSIONS_RELEASES_URL
        if (-not $releases) { $releases = 'https://github.com/joshwlivingston/bot-sessions/releases' }
        $defaultDir = Join-Path $env:LOCALAPPDATA 'Programs\bot-sessions'
        $dir = $env:BOT_SESSIONS_INSTALL_DIR
        if (-not $dir) { $dir = $defaultDir }

        # A 32-bit PowerShell on a 64-bit system reports x86 and names the real
        # architecture in PROCESSOR_ARCHITEW6432.
        $cpu = $env:PROCESSOR_ARCHITEW6432
        if (-not $cpu) { $cpu = $env:PROCESSOR_ARCHITECTURE }
        switch ($cpu) {
            'AMD64' { $arch = 'amd64' }
            'ARM64' { $arch = 'arm64' }
            default { Stop-Install "unsupported architecture: $cpu" }
        }

        $tag = $Version
        if (-not $tag) {
            # GitHub redirects <releases>/latest to <releases>/tag/<tag>.
            try {
                $response = Invoke-WebRequest -UseBasicParsing -Uri "$releases/latest"
            } catch {
                if ($_.Exception.Response) {
                    $code = [int]$_.Exception.Response.StatusCode
                    if ($code -eq 404) { Stop-NoRelease $releases }
                    Stop-Install "$releases/latest returned HTTP $code"
                }
                Stop-Install "could not reach $releases/latest: $($_.Exception.Message)"
            }
            if ($response.BaseResponse.ResponseUri) {
                $url = $response.BaseResponse.ResponseUri.AbsoluteUri
            } else {
                $url = $response.BaseResponse.RequestMessage.RequestUri.AbsoluteUri
            }
            if ($url -notmatch '/tag/([^/]+)$') { Stop-NoRelease $releases }
            $tag = $Matches[1]
        }
        $archive = "bot-sessions_$($tag -replace '^v', '')_windows_$arch.zip"

        $tmp = Join-Path ([IO.Path]::GetTempPath()) ([IO.Path]::GetRandomFileName())
        New-Item -ItemType Directory -Path $tmp | Out-Null
        try {
            Write-Output "Downloading bot-sessions $tag for windows/$arch"
            foreach ($file in $archive, 'checksums.txt') {
                try {
                    Invoke-WebRequest -UseBasicParsing -Uri "$releases/download/$tag/$file" -OutFile (Join-Path $tmp $file)
                } catch {
                    Stop-Install "could not download $releases/download/$tag/$file"
                }
            }

            $want = $null
            foreach ($line in Get-Content (Join-Path $tmp 'checksums.txt')) {
                $fields = -split $line
                if ($fields.Count -eq 2 -and $fields[1] -eq $archive) { $want = $fields[0].ToLower() }
            }
            if (-not $want) { Stop-Install "checksums.txt lacks $archive" }
            $got = (Get-FileHash -Algorithm SHA256 (Join-Path $tmp $archive)).Hash.ToLower()
            if ($got -ne $want) { Stop-Install "checksum mismatch for ${archive}: got $got, want $want" }

            Expand-Archive -Path (Join-Path $tmp $archive) -DestinationPath (Join-Path $tmp 'out')
            New-Item -ItemType Directory -Force -Path $dir | Out-Null
            $bin = Join-Path $dir 'bot-sessions.exe'
            Install-Binary (Join-Path $tmp 'out\bot-sessions.exe') $bin
            Write-Output "Installed bot-sessions $tag to $bin"
        } finally {
            # A failed cleanup leaves a folder in the temp folder and keeps the install.
            try { Remove-Item -Recurse -Force $tmp } catch {}
        }

        # The raw value keeps entries such as %USERPROFILE%\bin unexpanded.
        $userPath = (Get-Item 'HKCU:\Environment').GetValue('Path', '', 'DoNotExpandEnvironmentNames')
        $userDirs = ($userPath -split ';') | ForEach-Object { [Environment]::ExpandEnvironmentVariables($_) }
        $onPath = ($env:Path -split ';') -contains $dir
        if ($dir -eq $defaultDir -and -not ($userDirs -contains $dir)) {
            $newPath = if ($userPath) { "$userPath;$dir" } else { $dir }
            Set-ItemProperty -Path 'HKCU:\Environment' -Name Path -Value $newPath -Type ExpandString
            # Setting a variable through .NET tells open programs, such as
            # Explorer, to reload the environment, so new terminals see the PATH.
            [Environment]::SetEnvironmentVariable('BOT_SESSIONS_INSTALL', '1', 'User')
            [Environment]::SetEnvironmentVariable('BOT_SESSIONS_INSTALL', $null, 'User')
            $env:Path = "$env:Path;$dir"
            Write-Output "Added $dir to your user PATH"
        } elseif (-not $onPath) {
            Write-Output "$dir is not on PATH; add it to run bot-sessions"
        }
    }

    $protocols = [Net.ServicePointManager]::SecurityProtocol
    try {
        # Windows PowerShell 5.1 on older systems lists protocols without
        # TLS 1.2, and GitHub requires it. The value 0 lets the system choose.
        if ($protocols -ne 0) {
            [Net.ServicePointManager]::SecurityProtocol = $protocols -bor [Net.SecurityProtocolType]::Tls12
        }
        Install-BotSessions
    } catch {
        $message = $_.Exception.Message
        if (-not $message.StartsWith('bot-sessions install: ')) { $message = "bot-sessions install: $message" }
        # Run as a file, the script prints one line instead of an error record
        # wrapped to the console's width. Under iex, exit would close the
        # caller's window, so the error is thrown and powershell -c exits with 1.
        if ($PSCommandPath) {
            [Console]::Error.WriteLine($message)
            exit 1
        }
        throw $message
    } finally {
        # The setting is process-wide and would otherwise outlast the script under iex.
        [Net.ServicePointManager]::SecurityProtocol = $protocols
    }
} @args
