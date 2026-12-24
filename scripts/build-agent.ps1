param([string]$Version = '0.6.1')
$ErrorActionPreference = 'Stop'
if ($Version -notmatch '^\d+\.\d+\.\d+([-.][A-Za-z0-9.]+)?$') { throw 'Invalid version' }
$root = Split-Path $PSScriptRoot -Parent
Push-Location $root
$previous = @{}
foreach ($name in @('GOOS','GOARCH','CGO_ENABLED')) { $previous[$name] = [Environment]::GetEnvironmentVariable($name) }
try {
  $html = Get-Content internal/ui/assets/index.html -Raw
  if ($html -notmatch '/assets/[^" ]+\.js') { throw 'Run scripts/build-ui.ps1 first; refusing a placeholder Web build.' }
  $env:GOOS = 'windows'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'
  New-Item -ItemType Directory -Force dist/release | Out-Null
  go build -trimpath -ldflags "-s -w -H=windowsgui -X main.version=$Version" -o dist/release/uart2llm-agent-windows-x64.exe ./cmd/uart2llm
  if ($LASTEXITCODE -ne 0) { throw 'Agent build failed' }
  go build -trimpath -ldflags "-s -w -X main.version=$Version" -o dist/release/uart2llm-cli.exe ./cmd/uart2llm
  if ($LASTEXITCODE -ne 0) { throw 'CLI build failed' }
  Copy-Item dist/release/uart2llm-cli.exe dist/uart2llm-cli.exe -Force
  $utf8NoBom = New-Object System.Text.UTF8Encoding($false)
  $notices = Get-ChildItem internal/notices -Filter '*.txt' | Sort-Object Name | ForEach-Object {
    "--- $($_.Name) ---`n" + (Get-Content $_.FullName -Raw)
  }
  [System.IO.File]::WriteAllText((Join-Path $root 'dist/release/LICENSES.txt'), ($notices -join "`n"), $utf8NoBom)
  Copy-Item docs/RELEASE.md dist/release/README.md -Force
  Copy-Item docs/QUICKSTART.txt dist/release/QUICKSTART.txt -Force
  $hashLines = foreach ($f in @('uart2llm-agent-windows-x64.exe', 'uart2llm-cli.exe', 'LICENSES.txt', 'README.md', 'QUICKSTART.txt')) {
    $h = (Get-FileHash (Join-Path $root "dist/release/$f") -Algorithm SHA256).Hash.ToLowerInvariant()
    "$h  $f"
  }
  [System.IO.File]::WriteAllText((Join-Path $root 'dist/release/SHA256SUMS'), (($hashLines -join "`n") + "`n"), $utf8NoBom)
} finally {
  foreach ($name in $previous.Keys) { [Environment]::SetEnvironmentVariable($name, $previous[$name]) }
  Pop-Location
}
