# Removes Halyard from this account on Windows for a zip or install.ps1
# install. The setup (Halyard-Setup-<version>.exe, packaging/windows/halyard.iss)
# does the same steps itself when it is uninstalled from Settings > Apps >
# Installed apps; there the archive goes only if the person ticks "Also
# delete my archive".
# This script NEVER deletes the archive: that is a separate step in the app
# ("Delete archive"), which asks you to type a confirmation.
#
#   powershell -ExecutionPolicy Bypass -File uninstall.ps1 [-BinDir <folder with the programs>]
param(
    [string]$BinDir = (Split-Path -Parent $PSCommandPath),
    [string]$StartMenu = [Environment]::GetFolderPath('Programs')
)
$ErrorActionPreference = 'Stop'

# Windows PowerShell 5.1 turns a native program's stderr into a terminating
# error while $ErrorActionPreference is 'Stop' (for example schtasks saying
# the task does not exist). Native programs therefore run with 'Continue'
# and are judged by their exit code only.
function Invoke-NativeProgram {
    param([string]$Exe, [string[]]$Arguments, [switch]$Quiet)
    $saved = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        if ($Quiet) { & $Exe @Arguments 2>&1 | Out-Null } else { & $Exe @Arguments | Out-Host }
        return $LASTEXITCODE
    } finally {
        $ErrorActionPreference = $saved
    }
}

# 1. Let Halyard remove its own entries from AI apps and turn off start at
#    login (it backs up each AI app's settings first).
$app = Join-Path $BinDir 'halyard.exe'
if (Test-Path -LiteralPath $app -PathType Leaf) {
    $code = Invoke-NativeProgram -Exe $app -Arguments @('uninstall')
    if ($code -ne 0) { Write-Warning 'Halyard could not finish its own clean-up; continuing.' }
} else {
    # Fallback without the app: turn off start at login by hand. This is a
    # per-user task; no administrator rights are needed.
    # A missing task is fine: exit code 1, ignored.
    [void](Invoke-NativeProgram -Exe 'schtasks.exe' -Arguments @('/Delete', '/TN', '\Halyard\Daemon', '/F') -Quiet)
    $xml = Join-Path $env:LOCALAPPDATA 'Halyard\autostart\halyard-daemon-task.xml'
    if (Test-Path -LiteralPath $xml) { Remove-Item -LiteralPath $xml -Force }
    Write-Warning 'Remove the "halyard" and "halyard-code" entries from your AI apps'' MCP settings by hand.'
}

# 2. Remove the program files only, never the data folder. Start at login is
#    off by now, so nothing starts the background program again.
Get-Process -Name 'halyard', 'halyard-daemon' -ErrorAction SilentlyContinue |
    Where-Object { $_.Path -and [IO.Path]::GetDirectoryName($_.Path) -eq $BinDir } |
    ForEach-Object { Stop-Process -InputObject $_ -Force; [void]$_.WaitForExit(20000) }
foreach ($name in 'halyard.exe', 'halyard-daemon.exe', 'halyard-mcp.exe') {
    $p = Join-Path $BinDir $name
    if (Test-Path -LiteralPath $p -PathType Leaf) { Remove-Item -LiteralPath $p -Force }
}

# 3. The Start menu entry, only when it opens the Halyard of this folder.
$lnk = if ($StartMenu) { Join-Path $StartMenu 'Halyard.lnk' }
if ($lnk -and (Test-Path -LiteralPath $lnk -PathType Leaf)) {
    try {
        $target = (New-Object -ComObject WScript.Shell).CreateShortcut($lnk).TargetPath
        if ($target -eq (Join-Path $BinDir 'halyard.exe')) { Remove-Item -LiteralPath $lnk -Force }
    } catch { Write-Warning "The Start menu entry $lnk could not be removed." }
}

Write-Output 'Halyard was removed. Your archive was kept. To delete it, use "Delete archive" in the app before uninstalling.'
