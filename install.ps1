# teamx installer for Windows (PowerShell 5.1 and 7): downloads a release, verifies its sha256,
# installs teamx.exe without administrator rights, puts it on the user PATH and wires every
# agent found on PATH (claude, codex, hermes).
#
#   $env:TEAMX_URL='https://your-teamx-server'; irm https://raw.githubusercontent.com/enyonee/teamx/main/install.ps1 | iex
#
# Environment:
#   TEAMX_URL            server URL saved into the agent config (required)
#   TEAMX_VERSION        release tag, e.g. v0.2.1 (default: latest)
#   TEAMX_BIN_DIR        install directory (default: %LOCALAPPDATA%\Programs\teamx)
#   TEAMX_DOWNLOAD_BASE  override the download base: a URL or a local directory (testing, mirrors)

# Everything runs in a script block: piped into iex the script shares the caller's session, so
# it must neither leave variables behind nor call exit (that would close the user's window).
& {
    Set-StrictMode -Version 3.0
    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue' # the progress bar makes downloads slow in 5.1
    $repo = 'enyonee/teamx'

    if (-not $env:TEAMX_URL) {
        throw "teamx install: TEAMX_URL is required: `$env:TEAMX_URL='https://your-server'; irm https://raw.githubusercontent.com/$repo/main/install.ps1 | iex"
    }
    if ($env:TEAMX_URL -notmatch '^https?://') {
        throw "teamx install: TEAMX_URL must start with http:// or https:// (got '$($env:TEAMX_URL)')"
    }
    if ([System.Environment]::OSVersion.Platform -ne 'Win32NT') {
        throw 'teamx install: install.ps1 is for Windows; on Linux and macOS use install.sh'
    }
    # PowerShell 5.1 may not offer TLS 1.2 by default; GitHub requires it
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

    # the architecture of Windows itself: a 32-bit or emulated PowerShell reports its own
    $machine = $env:PROCESSOR_ARCHITEW6432
    if (-not $machine) { $machine = $env:PROCESSOR_ARCHITECTURE }
    try {
        $osArch = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()
        if ($osArch -eq 'Arm64') { $machine = 'ARM64' }
    } catch {
        Write-Verbose 'RuntimeInformation is not available; using PROCESSOR_ARCHITECTURE'
    }
    switch ($machine) {
        'AMD64' { $arch = 'amd64' }
        'ARM64' { $arch = 'arm64' }
        default { throw "teamx install: unsupported architecture '$machine' (amd64 and arm64 only)" }
    }

    $ver = $env:TEAMX_VERSION
    if (-not $ver) {
        try {
            $ver = (Invoke-RestMethod -UseBasicParsing -Uri "https://api.github.com/repos/$repo/releases/latest").tag_name
        } catch {
            throw "teamx install: cannot determine the latest release of $repo ($($_.Exception.Message)); set `$env:TEAMX_VERSION, e.g. 'v0.2.1'"
        }
        if ($ver -notmatch '^v') { throw "teamx install: no release found for $repo" }
    }

    $base = $env:TEAMX_DOWNLOAD_BASE
    if (-not $base) { $base = "https://github.com/$repo/releases/download/$ver" }
    $archive = "teamx_${ver}_windows_${arch}.zip"
    $binDir = $env:TEAMX_BIN_DIR
    if (-not $binDir) {
        $local = $env:LOCALAPPDATA
        if (-not $local) { $local = Join-Path $env:USERPROFILE 'AppData\Local' }
        $binDir = Join-Path $local 'Programs\teamx'
    }

    $tmp = Join-Path ([System.IO.Path]::GetTempPath()) ('teamx-install-' + [guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $tmp | Out-Null
    try {
        foreach ($name in @($archive, 'checksums.txt')) {
            $dest = Join-Path $tmp $name
            if ($base -match '^https?://') {
                Write-Output "teamx install: downloading $base/$name"
                try {
                    Invoke-WebRequest -UseBasicParsing -Uri "$base/$name" -OutFile $dest
                } catch {
                    throw "teamx install: download failed: $base/$name ($($_.Exception.Message))"
                }
            } else {
                $src = Join-Path $base $name
                if (-not (Test-Path -LiteralPath $src -PathType Leaf)) { throw "teamx install: $src not found" }
                Copy-Item -LiteralPath $src -Destination $dest
            }
        }

        $want = $null
        foreach ($line in Get-Content -LiteralPath (Join-Path $tmp 'checksums.txt')) {
            $f = -split $line
            if ($f.Count -ge 2 -and $f[1].TrimStart('*') -eq $archive) { $want = $f[0].ToLowerInvariant() }
        }
        if (-not $want) { throw "teamx install: $archive is not listed in checksums.txt" }
        $got = (Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $tmp $archive)).Hash.ToLowerInvariant()
        if ($want -ne $got) { throw "teamx install: sha256 mismatch for $archive (expected $want, got $got)" }
        Write-Output 'teamx install: sha256 ok'

        $unpacked = Join-Path $tmp 'unpacked'
        Expand-Archive -LiteralPath (Join-Path $tmp $archive) -DestinationPath $unpacked
        $new = Join-Path $unpacked 'teamx.exe'
        if (-not (Test-Path -LiteralPath $new -PathType Leaf)) { throw "teamx install: $archive holds no teamx.exe" }

        try {
            New-Item -ItemType Directory -Force -Path $binDir | Out-Null
        } catch {
            throw "teamx install: cannot create $binDir ($($_.Exception.Message)); set `$env:TEAMX_BIN_DIR to a writable directory"
        }
        $exe = Join-Path $binDir 'teamx.exe'
        # a running teamx.exe (the MCP server of an open agent) cannot be overwritten, but it
        # can be renamed; the old copy is removed on the next install once nothing runs it
        Get-ChildItem -LiteralPath $binDir -Filter 'teamx.exe.old-*' -ErrorAction SilentlyContinue |
            Remove-Item -Force -ErrorAction SilentlyContinue
        if (Test-Path -LiteralPath $exe) {
            Rename-Item -LiteralPath $exe -NewName ('teamx.exe.old-' + [DateTime]::UtcNow.ToString('yyyyMMddHHmmss'))
        }
        try {
            Copy-Item -LiteralPath $new -Destination $exe
        } catch {
            throw "teamx install: cannot write $exe ($($_.Exception.Message)); set `$env:TEAMX_BIN_DIR to a writable directory"
        }
        $version = & $exe version
        if ($LASTEXITCODE -ne 0) { throw "teamx install: $exe does not run (exit code $LASTEXITCODE)" }
        Write-Output "teamx install: installed $version to $exe"
    } finally {
        Remove-Item -LiteralPath $tmp -Recurse -Force -ErrorAction SilentlyContinue
    }

    # the user PATH, edited in the registry as it is stored (REG_EXPAND_SZ keeps entries such
    # as %USERPROFILE%\bin unexpanded); no administrator rights needed
    $norm = { param($p) [System.Environment]::ExpandEnvironmentVariables($p).TrimEnd('\').ToLowerInvariant() }
    $envKey = Get-Item -LiteralPath 'HKCU:\Environment'
    $userPath = [string]$envKey.GetValue('Path', '', 'DoNotExpandEnvironmentNames')
    $entries = @($userPath -split ';' | Where-Object { $_ })
    if (@($entries | Where-Object { (& $norm $_) -eq (& $norm $binDir) }).Count -eq 0) {
        $kind = 'ExpandString'
        if ($envKey.GetValueNames() -contains 'Path') { $kind = $envKey.GetValueKind('Path').ToString() }
        New-ItemProperty -LiteralPath 'HKCU:\Environment' -Name Path -Value (($entries + $binDir) -join ';') -PropertyType $kind -Force | Out-Null
        # setting a variable through .NET broadcasts WM_SETTINGCHANGE: new windows see the PATH
        [System.Environment]::SetEnvironmentVariable('TEAMX_INSTALL_REFRESH', '1', 'User')
        [System.Environment]::SetEnvironmentVariable('TEAMX_INSTALL_REFRESH', $null, 'User')
        Write-Output "teamx install: added $binDir to the user PATH (new terminals pick it up)"
    }
    if (@($env:Path -split ';' | Where-Object { $_ -and (& $norm $_) -eq (& $norm $binDir) }).Count -eq 0) {
        $env:Path = "$env:Path;$binDir"
    }

    $found = $false
    foreach ($agent in @('claude', 'codex', 'hermes')) {
        if (Get-Command $agent -ErrorAction SilentlyContinue) {
            $found = $true
            Write-Output "teamx install: wiring $agent"
            & $exe install --agent $agent --url $env:TEAMX_URL
            if ($LASTEXITCODE -ne 0) { Write-Warning "teamx install: teamx install --agent $agent failed (exit code $LASTEXITCODE)" }
        }
    }
    if (-not $found) {
        Write-Output "teamx install: no agent (claude, codex, hermes) found on PATH; run: teamx install --agent <agent> --url $($env:TEAMX_URL)"
    }
}
