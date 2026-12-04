# Installs the newest bot-sessions release on Windows.
# Usage: irm https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.ps1 | iex

# The script block keeps settings and variables out of the caller's session,
# because iex runs the script in that session.
& {
    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue'

    function Stop-Install($message) {
        throw "bot-sessions install: $message"
    }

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

    # GitHub redirects <releases>/latest to <releases>/tag/<tag>.
    try {
        $response = Invoke-WebRequest -UseBasicParsing -Uri "$releases/latest"
    } catch {
        Stop-Install "could not reach $releases/latest"
    }
    if ($response.BaseResponse.ResponseUri) {
        $url = $response.BaseResponse.ResponseUri.AbsoluteUri
    } else {
        $url = $response.BaseResponse.RequestMessage.RequestUri.AbsoluteUri
    }
    if ($url -notmatch '/tag/([^/]+)$') { Stop-Install "no release found at $releases" }
    $tag = $Matches[1]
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
        Copy-Item -Force (Join-Path $tmp 'out\bot-sessions.exe') $bin
        Write-Output "Installed bot-sessions $tag to $bin"
    } finally {
        # A failed cleanup leaves a folder in the temp folder and keeps the install.
        try { Remove-Item -Recurse -Force $tmp } catch {}
    }

    $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
    $onPath = ($env:Path -split ';') -contains $dir
    if ($dir -eq $defaultDir -and -not (($userPath -split ';') -contains $dir)) {
        $newPath = if ($userPath) { "$userPath;$dir" } else { $dir }
        [Environment]::SetEnvironmentVariable('Path', $newPath, 'User')
        $env:Path = "$env:Path;$dir"
        Write-Output "Added $dir to your user PATH"
    } elseif (-not $onPath) {
        Write-Output "$dir is not on PATH; add it to run bot-sessions"
    }
}
