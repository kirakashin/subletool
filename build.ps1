# Local Windows build: icon resources + GUI subsystem (no console window on double-click).
#   .\build.ps1            → subletool.exe (app window)
#   .\build.ps1 -Console   → subletool.exe with a console window (handy for debugging: logs on screen)
param([switch]$Console)
$ErrorActionPreference = 'Stop'
Set-Location $PSScriptRoot

go generate ./...
if ($LASTEXITCODE) { exit $LASTEXITCODE }

$ldflags = '-s -w'
if (-not $Console) { $ldflags += ' -H=windowsgui' }
go build -trimpath -ldflags $ldflags -o subletool.exe ./cmd/subletool
if ($LASTEXITCODE) { exit $LASTEXITCODE }

$size = '{0:N1} MB' -f ((Get-Item subletool.exe).Length / 1MB)
Write-Host "OK: subletool.exe ($size)$(if ($Console) { ', console' })"
