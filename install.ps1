# Pocket Alert CLI installer for Windows.
#
#   irm https://raw.githubusercontent.com/PocketAlert/cli/main/install.ps1 | iex
#
# Environment:
#   POCKETALERT_VERSION      tag to install, e.g. v2.2.0 (default: latest)
#   POCKETALERT_INSTALL_DIR  target directory
#                            (default: %LOCALAPPDATA%\Programs\pocketalert)

# A function, so that nothing here changes the session it is piped into.
function Install-PocketAlert {
    $ErrorActionPreference = 'Stop'
    # The progress bar slows downloads down a lot in Windows PowerShell 5.1.
    $ProgressPreference = 'SilentlyContinue'
    # Windows PowerShell 5.1 may still start with TLS 1.0, which GitHub refuses.
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

    $repo = 'PocketAlert/cli'
    # ARM64 Windows runs the x64 build in emulation.
    $archive = 'pocketalert_windows_amd64.zip'
    $version = $env:POCKETALERT_VERSION
    if (-not $version -or $version -eq 'latest') {
        $version = 'latest'
        $base = "https://github.com/$repo/releases/latest/download"
    } else {
        $base = "https://github.com/$repo/releases/download/$version"
    }

    $dir = $env:POCKETALERT_INSTALL_DIR
    if (-not $dir) { $dir = Join-Path $env:LOCALAPPDATA 'Programs\pocketalert' }

    $tmp = Join-Path ([IO.Path]::GetTempPath()) ([IO.Path]::GetRandomFileName())
    New-Item -ItemType Directory -Path $tmp | Out-Null
    try {
        Write-Host "Downloading $archive ($version)..."
        $zip = Join-Path $tmp $archive
        $sums = Join-Path $tmp 'checksums.txt'
        Invoke-WebRequest -UseBasicParsing -Uri "$base/$archive" -OutFile $zip
        Invoke-WebRequest -UseBasicParsing -Uri "$base/checksums.txt" -OutFile $sums

        $line = Get-Content $sums | Where-Object { $_ -match "\s$([regex]::Escape($archive))$" } | Select-Object -First 1
        if (-not $line) { throw "$archive is missing from checksums.txt" }
        $expected = ($line -split '\s+')[0]
        if ((Get-FileHash -Algorithm SHA256 -Path $zip).Hash -ne $expected) { throw "checksum mismatch for $archive" }

        Expand-Archive -Path $zip -DestinationPath $tmp -Force
        New-Item -ItemType Directory -Force -Path $dir | Out-Null
        $exe = Join-Path $dir 'pocketalert.exe'
        # A running .exe can't be overwritten, but it can be renamed.
        if (Test-Path $exe) {
            Remove-Item "$exe.old" -Force -ErrorAction SilentlyContinue
            Move-Item $exe "$exe.old" -Force
        }
        Copy-Item (Join-Path $tmp 'pocketalert.exe') $exe -Force
        Remove-Item "$exe.old" -Force -ErrorAction SilentlyContinue
    } finally {
        Remove-Item $tmp -Recurse -Force -ErrorAction SilentlyContinue
    }

    # Read and written through the registry: other entries may hold variables
    # like %USERPROFILE%, which the usual call would replace with their value.
    $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
    $path = [string]$key.GetValue('Path', '', 'DoNotExpandEnvironmentNames')
    $entries = @($path -split ';' | Where-Object { $_ })
    if ($entries -notcontains $dir) {
        $key.SetValue('Path', (($entries + $dir) -join ';'), 'ExpandString')
        # Tells running programs that PATH changed; the value itself is not needed.
        [Environment]::SetEnvironmentVariable('POCKETALERT_PATH_REFRESH', $null, 'User')
    }
    $key.Close()
    if (($env:Path -split ';') -notcontains $dir) { $env:Path = "$env:Path;$dir" }

    Write-Host "Installed $(& $exe version | Select-Object -First 1) to $dir"
    Write-Host 'Sign in with: pocketalert auth'
    Write-Host 'Terminals and editors that are already open need a restart to find the command.'
}

Install-PocketAlert
