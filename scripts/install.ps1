# MailArchive installer for Windows.
# Installs for the current user only - no admin rights, nothing system-wide.
#
#   Install / update (PowerShell):  irm https://github.com/BlackIc3/MailArchive/releases/latest/download/install.ps1 | iex
#   Uninstall: Settings -> Apps -> MailArchive, or run uninstall.ps1 in the install folder.
#
# Your archived e-mails are never touched by this script.

& {
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'   # Invoke-WebRequest is much faster without the progress bar
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

# Release assets; MAILARCHIVE_BASE_URL overrides it (e.g. for testing a fork).
$BaseUrl = if ($env:MAILARCHIVE_BASE_URL) { $env:MAILARCHIVE_BASE_URL } else { 'https://github.com/BlackIc3/MailArchive/releases/latest/download' }

$De = (Get-Culture).TwoLetterISOLanguageName -eq 'de'
# This file must stay pure ASCII: 'irm | iex' on Windows PowerShell 5.1 may
# decode it with the wrong charset. Umlauts are written as {ae} {oe} {ue}.
function L($de, $en) {
    if (-not $De) { return $en }
    return $de.Replace('{ae}', [string][char]0xE4).Replace('{oe}', [string][char]0xF6).Replace('{ue}', [string][char]0xFC)
}
function Say($de, $en) { Write-Host (L $de $en) }

$Arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'arm64' } else { 'amd64' }
$Asset = "MailArchive_windows_$Arch.zip"
$InstallDir = Join-Path $env:LOCALAPPDATA 'Programs\MailArchive'
$Exe = Join-Path $InstallDir 'MailArchive.exe'
$ConfigDir = Join-Path $env:APPDATA 'MailArchive'
$StartMenu = Join-Path ([Environment]::GetFolderPath('Programs')) 'MailArchive.lnk'
$Desktop = Join-Path ([Environment]::GetFolderPath('Desktop')) 'MailArchive.lnk'
$UninstallKey = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\MailArchive'

function Stop-MailArchive {
    $procs = Get-Process -Name MailArchive -ErrorAction SilentlyContinue
    if (-not $procs) { return }
    Say 'Beende laufendes MailArchive ...' 'Stopping running MailArchive ...'
    # Ask the running app to quit gracefully (it stops running jobs safely).
    try {
        $info = Get-Content (Join-Path $ConfigDir 'instance.json') -Raw | ConvertFrom-Json
        $origin = "http://127.0.0.1:$($info.port)"
        Invoke-RestMethod -Method Post -Uri "$origin/api/quit" -Headers @{ Origin = $origin } -ContentType 'application/json' -Body '{}' -TimeoutSec 5 | Out-Null
        $procs | Wait-Process -Timeout 15 -ErrorAction SilentlyContinue
    } catch { }
    Get-Process -Name MailArchive -ErrorAction SilentlyContinue | Stop-Process -Force
}

$Tmp = Join-Path ([IO.Path]::GetTempPath()) ("mailarchive-" + [Guid]::NewGuid())
New-Item -ItemType Directory -Path $Tmp | Out-Null
try {
    Say 'Lade MailArchive herunter ...' 'Downloading MailArchive ...'
    Invoke-WebRequest -UseBasicParsing -Uri "$BaseUrl/$Asset" -OutFile (Join-Path $Tmp $Asset)
    Invoke-WebRequest -UseBasicParsing -Uri "$BaseUrl/checksums.txt" -OutFile (Join-Path $Tmp 'checksums.txt')

    $expected = (Get-Content (Join-Path $Tmp 'checksums.txt') | Where-Object { $_ -match "\s\*?$([regex]::Escape($Asset))$" }) -replace '\s.*$', ''
    $actual = (Get-FileHash -Algorithm SHA256 (Join-Path $Tmp $Asset)).Hash
    if (-not $expected -or $expected.ToLower() -ne $actual.ToLower()) {
        throw (L 'Pr{ue}fsumme stimmt nicht - Download besch{ae}digt?' 'Checksum mismatch - corrupted download?')
    }

    Stop-MailArchive
    New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
    Expand-Archive -Path (Join-Path $Tmp $Asset) -DestinationPath $InstallDir -Force
    # Files fetched by PowerShell carry no Mark-of-the-Web; strip it defensively anyway.
    Get-ChildItem $InstallDir -Recurse | Unblock-File

    # Uninstaller (per-user entry under Settings -> Apps).
    $uninstall = @"
`$ErrorActionPreference = 'SilentlyContinue'
Get-Process -Name MailArchive | Stop-Process -Force
Remove-Item -Force '$StartMenu', '$Desktop'
Remove-Item -Recurse -Force '$UninstallKey'
Set-Location `$env:TEMP
Start-Sleep -Seconds 1
Remove-Item -Recurse -Force '$InstallDir'
"@
    Set-Content -Path (Join-Path $InstallDir 'uninstall.ps1') -Value $uninstall -Encoding UTF8

    $shell = New-Object -ComObject WScript.Shell
    foreach ($lnkPath in @($StartMenu, $Desktop)) {
        $lnk = $shell.CreateShortcut($lnkPath)
        $lnk.TargetPath = $Exe
        $lnk.WorkingDirectory = $InstallDir
        $lnk.Description = 'MailArchive'
        $lnk.Save()
    }

    New-Item -Path $UninstallKey -Force | Out-Null
    $props = @{
        DisplayName     = 'MailArchive'
        DisplayIcon     = $Exe
        Publisher       = 'MailArchive'
        InstallLocation = $InstallDir
        UninstallString = "powershell.exe -NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File `"$InstallDir\uninstall.ps1`""
        NoModify        = 1
        NoRepair        = 1
    }
    foreach ($k in $props.Keys) { Set-ItemProperty -Path $UninstallKey -Name $k -Value $props[$k] }

    Say "Installiert nach $InstallDir" "Installed to $InstallDir"
    Start-Process -FilePath $Exe -WorkingDirectory $InstallDir
    Say 'MailArchive wird gestartet - es {oe}ffnet sich gleich im Browser.' 'Starting MailArchive - it will open in your browser.'
}
catch {
    Say "Fehler: $($_.Exception.Message)" "Error: $($_.Exception.Message)"
}
finally {
    Remove-Item -Recurse -Force $Tmp -ErrorAction SilentlyContinue
}
}
