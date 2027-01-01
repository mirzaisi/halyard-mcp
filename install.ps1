# Halyard installer for Windows 10 and 11 (64-bit). No administrator rights needed.
#
#   irm https://raw.githubusercontent.com/mirzaisi/halyard-mcp/main/install.ps1 | iex
#
# What it does, in this order, and nothing else:
#   1. Downloads halyard-<version>-windows-x64.zip and SHA256SUMS.txt from the project's GitHub release
#      (the latest one, or -Version), or takes both from a folder of yours (-Source).
#   2. Checks the zip's SHA-256 against SHA256SUMS.txt. If they differ it stops and changes nothing.
#   3. Puts the programs into %LOCALAPPDATA%\Programs\Halyard. On an update it first closes Halyard's own
#      window and background program from that folder. The data folder (your archive) is never touched.
#      Halyard gets an entry in your Start menu, so typing its name finds it.
#   4. Adds Halyard to the AI apps it finds (halyard setup --register-detected). Each app's settings file
#      is backed up first, and the other entries in it stay as they are.
#   5. Opens the Halyard window. Reading the risk note, scanning the code with your phone and choosing
#      chats are yours to do there.
# Running it again is safe: unchanged files are left alone and apps already set up are not changed.
#
# Options, as parameters with -File or as environment variables before "irm ... | iex":
#   -Version 0.1.0      HALYARD_VERSION      this release instead of the latest
#   -Source <folder>    HALYARD_SOURCE       a folder (or https address) holding the zip and SHA256SUMS.txt
#   -InstallDir <dir>   HALYARD_INSTALL_DIR  another place than %LOCALAPPDATA%\Programs\Halyard
#   -Apps <id,id>       HALYARD_APPS         only these AI apps (claude-desktop, claude-code, cursor,
#                                            copilot, codex, antigravity, gemini-cli, zed); "none" for none
#   -NoOpen             HALYARD_NO_OPEN=1    do not open the window at the end
#   -StartMenu <dir>    HALYARD_START_MENU   another folder for the Start menu entry; "none" for none
#
# The programs are not signed yet, so Windows may show "Windows protected your PC" when the window opens.
# Every step can also be done by hand: see docs/INSTALL.md. Halyard-Setup-<version>.exe from the same release
# installs into the same folder with a double-click (without step 4: the window adds Halyard to AI apps), and
# this script and the setup can each update an install made by the other.
& {
param(
    [string]$Version = $env:HALYARD_VERSION,
    [string]$Source = $env:HALYARD_SOURCE,
    [string]$InstallDir = $env:HALYARD_INSTALL_DIR,
    [string]$Apps = $env:HALYARD_APPS,
    [switch]$NoOpen = ($env:HALYARD_NO_OPEN -eq '1'),
    [string]$StartMenu = $env:HALYARD_START_MENU
)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue' # the progress bar makes downloads and unpacking very slow
function Say([string]$text) { Write-Host "Halyard: $text" }
trap { Say "stopped: $($_.Exception.Message)"; break }

if (-not [Environment]::Is64BitOperatingSystem) { throw 'Halyard needs 64-bit Windows 10 or 11.' }
$releases = 'https://github.com/mirzaisi/halyard-mcp/releases'
if (-not $Source) { $Source = if ($Version) { "$releases/download/v$Version" } else { "$releases/latest/download" } }
if (-not $InstallDir) { $InstallDir = Join-Path $env:LOCALAPPDATA 'Programs\Halyard' }
$InstallDir = [IO.Path]::GetFullPath($InstallDir)
$bin = Join-Path $InstallDir 'bin'
$remote = $Source -match '^[a-z]+://'
if ($remote -and $Source -notmatch '^https://') { throw "Only https addresses are allowed: $Source" }
if ($remote) { [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12 }

$work = Join-Path ([IO.Path]::GetTempPath()) ('halyard-install-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
New-Item -ItemType Directory -Path $work | Out-Null
try {
    function Fetch([string]$name) {
        $to = Join-Path $work $name
        if ($remote) { Invoke-WebRequest -UseBasicParsing -Uri "$Source/$name" -OutFile $to }
        else { Copy-Item -LiteralPath (Join-Path $Source $name) -Destination $to }
        return $to
    }

    # 1 and 2: the release, checked against its SHA-256 line.
    Say "getting the release from $Source"
    $found = @(foreach ($line in Get-Content -LiteralPath (Fetch 'SHA256SUMS.txt')) {
        if ($line -match '^([0-9a-fA-F]{64}) [ *](halyard-([0-9A-Za-z.+-]+)-windows-x64\.zip)$' -and (-not $Version -or $Matches[3] -eq $Version)) {
            [pscustomobject]@{ Hash = $Matches[1]; Name = $Matches[2]; Version = $Matches[3] }
        }
    })
    if ($found.Count -ne 1) { throw "SHA256SUMS.txt in $Source does not name exactly one Windows zip$(if ($Version) { " for version $Version" }). Nothing was installed." }
    $release = $found[0]
    $zip = Fetch $release.Name
    $hash = (Get-FileHash -LiteralPath $zip -Algorithm SHA256).Hash
    if ($hash -ne $release.Hash) {
        throw "$($release.Name) does not match SHA256SUMS.txt (expected $($release.Hash.ToLower()), got $($hash.ToLower())). The download was deleted and nothing was installed."
    }
    Say "$($release.Name): SHA-256 matches SHA256SUMS.txt"

    # 3: unpack, then replace only the files that differ.
    Expand-Archive -LiteralPath $zip -DestinationPath (Join-Path $work 'unpacked')
    $new = Join-Path $work 'unpacked\Halyard'
    foreach ($name in 'halyard.exe', 'halyard-daemon.exe', 'halyard-mcp.exe') {
        if (-not (Test-Path -LiteralPath (Join-Path $new "bin\$name"))) { throw "The zip has no Halyard\bin\$name. Nothing was installed." }
    }
    $changed = @(foreach ($f in Get-ChildItem -LiteralPath $new -Recurse -File) {
        $rel = $f.FullName.Substring($new.Length + 1)
        if ($rel -notmatch '^(README\.txt|LICENSE|THIRD_PARTY_NOTICES\.md|bin\\[A-Za-z0-9.-]+\.exe)$') { throw "The zip holds an unexpected file, $rel. Nothing was installed." }
        $dst = Join-Path $InstallDir $rel
        if (-not (Test-Path -LiteralPath $dst) -or (Get-FileHash -LiteralPath $dst).Hash -ne (Get-FileHash -LiteralPath $f.FullName).Hash) {
            [pscustomobject]@{ From = $f.FullName; To = $dst }
        }
    })
    if ($changed.Count -eq 0) {
        Say "version $($release.Version) is already in $InstallDir; no file was changed"
    } else {
        # Halyard's own window and background program from this folder only; AI apps keep their halyard-mcp.
        $ours = { @(Get-Process -Name 'halyard', 'halyard-daemon', 'halyard-daemon.exe.old-*' -ErrorAction SilentlyContinue |
            Where-Object { $_.Path -and [IO.Path]::GetDirectoryName($_.Path) -eq $bin }) }
        $running = & $ours
        if ($running.Count -gt 0) {
            Say 'closing the Halyard window and background program for the update (the window starts them again)'
            $running | Stop-Process -Force
            $running | Wait-Process -Timeout 20 -ErrorAction SilentlyContinue
        }
        foreach ($c in $changed) {
            New-Item -ItemType Directory -Force -Path (Split-Path -Parent $c.To) | Out-Null
            Copy-Item -LiteralPath $c.From -Destination "$($c.To).new" -Force
            # A running program cannot be overwritten, but it can be renamed; the old copy goes on the next run.
            if (Test-Path -LiteralPath $c.To) { Move-Item -LiteralPath $c.To -Destination "$($c.To).old-$([DateTime]::UtcNow.Ticks)" }
            Move-Item -LiteralPath "$($c.To).new" -Destination $c.To
        }
        # Task Scheduler starts the background program every 5 minutes when it does not run: one that started
        # meanwhile may be the old version. The next start, or Halyard's window, brings the new one.
        & $ours | Stop-Process -Force -ErrorAction SilentlyContinue
        Say "version $($release.Version) is in $InstallDir ($($changed.Count) file(s) written; the data folder was not touched)"
    }
    Get-ChildItem -LiteralPath $InstallDir, $bin -File -Filter '*.old-*' -ErrorAction SilentlyContinue |
        Remove-Item -Force -ErrorAction SilentlyContinue # still in use: removed on a later run
    if (Get-ChildItem -LiteralPath $bin -File -Filter 'halyard-mcp.exe.old-*' -ErrorAction SilentlyContinue) {
        Say 'an AI app still runs the old halyard-mcp.exe: close and reopen your AI apps to use the new one'
    }
} finally {
    Remove-Item -LiteralPath $work -Recurse -Force -ErrorAction SilentlyContinue
}

# The Start menu entry, as Halyard-Setup.exe makes it (same name, target and tooltip). Without it Halyard still works, so a failure only says so.
if (-not $StartMenu) { $StartMenu = [Environment]::GetFolderPath('Programs') }
if ($StartMenu -ne 'none') {
    try {
        $link = (New-Object -ComObject WScript.Shell).CreateShortcut((Join-Path $StartMenu 'Halyard.lnk'))
        $link.TargetPath = Join-Path $bin 'halyard.exe'
        $link.WorkingDirectory = $bin
        $link.Description = 'Halyard lets your AI app read the WhatsApp chats you choose.'
        $link.Save()
        Say 'Halyard is in your Start menu'
    } catch { Say "no Start menu entry was made ($($_.Exception.Message)); open $bin\halyard.exe instead" }
}

# 4: the AI apps. halyard.exe is a window program: piping its output makes PowerShell wait for it.
$halyard = Join-Path $bin 'halyard.exe'
$setupArgs = @('setup', '--json')
if (-not $Apps) { $setupArgs += '--register-detected' }
elseif ($Apps -ne 'none') { foreach ($id in $Apps.Split(',')) { $setupArgs += '--register', $id.Trim() } }
$out = & $halyard @setupArgs | Out-String
if ($LASTEXITCODE -eq 2) { throw "halyard setup did not accept -Apps '$Apps'." }
$report = $out | ConvertFrom-Json
$names = @{}; foreach ($c in $report.clients) { $names[$c.id] = $c.name }
$added = @(foreach ($c in $report.changes) { $names[$c.client] })
foreach ($c in $report.changes) { Say "added to $($names[$c.client]) ($($c.path))$(if ($c.backup) { "; backup $($c.backup)" })" }
foreach ($p in $report.problems) { Say "not done: $($p.step): $($p.reason)" }
$ready = @($report.clients | Where-Object { $_.state -eq 'registered' })
foreach ($c in $ready) { if ($added -notcontains $c.name) { Say "already set up in $($c.name)" } }
if ($ready.Count -eq 0) {
    Say 'no AI app is set up yet. Put this into your AI app''s MCP settings:'
    Write-Host $report.snippet
}

# 5: the window.
if (-not $NoOpen) {
    Say 'opening the Halyard window. If Windows says "Windows protected your PC", choose More info, then Run anyway.'
    Start-Process -FilePath $halyard
}
Write-Host ''
Say 'what only you can do now, in the Halyard window:'
Write-Host '  1. Read the risk note and agree to it.'
Write-Host '  2. On your phone: WhatsApp > the three-dot menu (Android) or Settings (iPhone) > Linked devices > Link a device, and scan the code.'
Write-Host '  3. Choose the chats your AI may read.'
if ($added.Count -gt 0) {
    Write-Host "  4. Close and reopen $($added -join ', ') to load Halyard (in Claude Code, a new session is enough)."
}
} @args
