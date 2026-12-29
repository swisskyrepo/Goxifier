# Builds Goxifier into .\bin and stages the WinDivert driver alongside it.
#
#   .\build.ps1              build
#   .\build.ps1 -Test        build and run the test suite
#   .\build.ps1 -NoDriver    skip downloading WinDivert

[CmdletBinding()]
param(
    [switch]$Test,
    [switch]$NoDriver
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $MyInvocation.MyCommand.Path
Set-Location $root

$bin = Join-Path $root 'bin'
New-Item -ItemType Directory -Force -Path $bin | Out-Null

$icon = Join-Path $root 'assets\icon.ico'
if (-not (Test-Path $icon)) {
    throw "assets\icon.ico is missing. It is a committed asset, not a build output; restore it from the repository."
}

Write-Host 'Embedding the manifest and icon...' -ForegroundColor Cyan
# The manifest asks for administrator rights, because WinDivert loads a kernel
# driver. The icon becomes the executable's resource, which is where Windows
# looks for the taskbar and Alt+Tab image.
# Pinned rather than @latest so a build is reproducible and does not change
# under CI without the change being visible here.
go run github.com/akavel/rsrc@v0.10.2 `
    -manifest 'cmd\goxifier\goxifier.manifest' `
    -ico 'assets\icon.ico' `
    -arch amd64 `
    -o 'cmd\goxifier\rsrc_windows_amd64.syso'
if ($LASTEXITCODE -ne 0) { throw 'embedding the manifest and icon failed' }

if ($Test) {
    Write-Host 'Running tests...' -ForegroundColor Cyan
    go test ./...
    if ($LASTEXITCODE -ne 0) { throw 'tests failed' }
}

Write-Host 'Building goxifier.exe...' -ForegroundColor Cyan
$env:GOOS = 'windows'
$env:GOARCH = 'amd64'
# Nothing here needs cgo. Pinning it keeps the build identical on a machine
# that happens to have a C toolchain installed.
$env:CGO_ENABLED = '0'
go build -ldflags '-H windowsgui -s -w' -o (Join-Path $bin 'goxifier.exe') ./cmd/goxifier
if ($LASTEXITCODE -ne 0) { throw 'build failed' }

if (-not $NoDriver) {
    $dll = Join-Path $bin 'WinDivert.dll'
    $sys = Join-Path $bin 'WinDivert64.sys'
    if ((Test-Path $dll) -and (Test-Path $sys)) {
        Write-Host 'WinDivert is already staged.' -ForegroundColor DarkGray
    } else {
        Write-Host 'Downloading WinDivert 2.2.2...' -ForegroundColor Cyan
        $url = 'https://github.com/basil00/WinDivert/releases/download/v2.2.2/WinDivert-2.2.2-A.zip'
        $expected = '63cb41763bb4b20f600b6de04e991a9c2be73279e317d4d82f237b150c5f3f15'
        $zip = Join-Path $env:TEMP 'WinDivert-2.2.2-A.zip'

        $prev = $ProgressPreference
        $ProgressPreference = 'SilentlyContinue'
        Invoke-WebRequest -Uri $url -OutFile $zip -UseBasicParsing
        $ProgressPreference = $prev

        $actual = (Get-FileHash $zip -Algorithm SHA256).Hash
        if ($actual -ne $expected.ToUpper()) {
            throw "WinDivert checksum mismatch: expected $expected, got $actual"
        }

        $extract = Join-Path $env:TEMP 'WinDivert-extract'
        Expand-Archive -Path $zip -DestinationPath $extract -Force
        $x64 = Join-Path $extract 'WinDivert-2.2.2-A\x64'

        # Copy only what is missing. Once the engine has run, Windows keeps the
        # driver file open until the WinDivert service is stopped, so
        # overwriting a file that is already the right version would fail the
        # build for no reason.
        foreach ($name in 'WinDivert.dll', 'WinDivert64.sys') {
            $dest = Join-Path $bin $name
            if (Test-Path $dest) { continue }
            try {
                Copy-Item (Join-Path $x64 $name) -Destination $dest -ErrorAction Stop
            } catch {
                throw ("Could not stage {0}: {1}`n" -f $name, $_.Exception.Message) +
                      'If Goxifier has been run on this machine the driver may still be loaded. ' +
                      'Close Goxifier and run "sc.exe stop WinDivert" from an elevated prompt, then build again.'
            }
        }
    }
}

Write-Host ''
Write-Host 'Done. Output:' -ForegroundColor Green
Get-ChildItem $bin | Select-Object Name, Length | Format-Table -AutoSize
Write-Host 'Run bin\goxifier.exe as Administrator.' -ForegroundColor Green
