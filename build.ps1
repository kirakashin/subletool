# Local Windows build: icon resources + GUI subsystem (no console window on double-click).
#   .\build.ps1            → subtool.exe (app window)
#   .\build.ps1 -Console   → subtool.exe with a console window (handy for debugging: logs on screen)
param([switch]$Console)
$ErrorActionPreference = 'Stop'
Set-Location $PSScriptRoot

go generate ./...
if ($LASTEXITCODE) { exit $LASTEXITCODE }

$ldflags = '-s -w'
if (-not $Console) { $ldflags += ' -H=windowsgui' }
go build -trimpath -ldflags $ldflags -o subtool.exe ./cmd/subtool
if ($LASTEXITCODE) { exit $LASTEXITCODE }

$size = '{0:N1} MB' -f ((Get-Item subtool.exe).Length / 1MB)
Write-Host "OK: subtool.exe ($size)$(if ($Console) { ', console' })"
