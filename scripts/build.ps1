# Builds LogTrim release package into .\dist.
#
#   powershell -NoProfile -ExecutionPolicy Bypass -File scripts\build.ps1
#   (add -Go <path to go.exe> when the toolchain is not on PATH or in a standard folder)
#
# Linker flags and why:
#   -H=windowsgui        GUI-subsystem exe: Windows opens no console window next
#                        to the app when it is started from Explorer, a shortcut
#                        or the Start menu. Started from an existing terminal it
#                        still prints there, so `logtrim.exe --version` works.
#   -s -w                strip symbols / DWARF: smaller exe.
#   -X ...production=1   production build (dev inspector and dev-only behaviour off).
#
# Source of truth for the version is appVersion in main.go.
param(
    [string]$Version = "",
    [string]$Go = ""
)
$ErrorActionPreference = "Stop"
$root = Split-Path -Parent (Split-Path -Parent $MyInvocation.MyCommand.Path)
if ($root -eq "") { $root = (Get-Location).Path }

if ($Version -eq "") {
    $m = Select-String -Path (Join-Path $root "main.go") -Pattern 'const appVersion = "([^"]+)"' | Select-Object -First 1
    if (-not $m) { throw "cannot find appVersion in main.go" }
    $Version = $m.Matches[0].Groups[1].Value
}
if ($Go -eq "") {
    $Go = (Get-Command go -ErrorAction SilentlyContinue | Select-Object -First 1 -ExpandProperty Source)
    if (-not $Go) {
        foreach ($cand in @("$env:ProgramFiles\Go\bin\go.exe", "$env:LOCALAPPDATA\Programs\Go\bin\go.exe", "C:\Go\bin\go.exe")) { if (Test-Path $cand) { $Go = $cand; break } }
    }
}
if (-not $Go -or -not (Test-Path $Go)) { throw "Go toolchain not found; pass -Go <path to go.exe>" }

$dist = Join-Path $root "dist"
$stageRoot = Join-Path $dist "_stage"
$name = "logtrim-v$Version-windows-amd64"
$pkg = Join-Path $stageRoot $name
$zip = Join-Path $dist "$name.zip"
New-Item -ItemType Directory -Force -Path $dist | Out-Null
Remove-Item -Recurse -Force $stageRoot -ErrorAction SilentlyContinue
New-Item -ItemType Directory -Force -Path (Join-Path $pkg "source") | Out-Null

$exe = Join-Path $pkg "logtrim.exe"
$ldflags = "-H=windowsgui -s -w -X github.com/egoist/mygo.production=1"
Push-Location $root
try {
    & $Go build -trimpath -ldflags $ldflags -o $exe .
    if ($LASTEXITCODE -ne 0) { throw "go build failed" }
} finally { Pop-Location }

# Sanity 1: the PE header must say GUI subsystem (2), else Windows shows a console.
$fs = [IO.File]::OpenRead($exe)
try {
    $br = New-Object IO.BinaryReader($fs)
    $fs.Position = 0x3C
    $pe = $br.ReadInt32()
    $fs.Position = $pe + 24 + 68
    $sub = $br.ReadUInt16()
} finally { $fs.Close() }
if ($sub -ne 2) { throw "exe is not a GUI-subsystem binary (subsystem=$sub); a console window would appear" }
# Sanity 2: version string.
$ver = (& $exe --version | Out-String).Trim()
if ($ver -ne "日志精简工具 $Version") { throw "unexpected --version output: [$ver]" }
Write-Host "built $ver  PE subsystem=GUI  size=$((Get-Item $exe).Length)"

# Source snapshot inside the package.
Get-ChildItem $root -Filter "*.go" | Copy-Item -Destination (Join-Path $pkg "source") -Force
foreach ($f in @("go.mod", "go.sum", "LICENSE", "README.md")) {
    if (Test-Path (Join-Path $root $f)) { Copy-Item (Join-Path $root $f) (Join-Path $pkg "source") -Force }
}
New-Item -ItemType Directory -Force -Path (Join-Path $pkg "docs") | Out-Null
Get-ChildItem (Join-Path $root "docs") -Filter "*.png" -ErrorAction SilentlyContinue | Copy-Item -Destination (Join-Path $pkg "docs") -Force
# The build script travels with the source snapshot so the package is self-contained.
New-Item -ItemType Directory -Force -Path (Join-Path $pkg "source\scripts") | Out-Null
Copy-Item (Join-Path $root "scripts\build.ps1") (Join-Path $pkg "source\scripts\build.ps1") -Force
if (Test-Path (Join-Path $root "docs\usage-zh.txt")) {
    New-Item -ItemType Directory -Force -Path (Join-Path $pkg "source\docs") | Out-Null
    Copy-Item (Join-Path $root "docs\usage-zh.txt") (Join-Path $pkg "source\docs\usage-zh.txt") -Force
}

# Usage note: maintained next to this script as docs/usage-zh.txt (UTF-8); the
# packaged copy holds a BOM so Notepad on any Windows version shows Chinese right.
$noteSrc = Join-Path $root "docs\usage-zh.txt"
if (-not (Test-Path $noteSrc)) { $noteSrc = Join-Path $stageRoot "使用说明.txt" }
if (-not (Test-Path $noteSrc)) { throw "missing docs\usage-zh.txt" }
$txt = [IO.File]::ReadAllText($noteSrc, [Text.Encoding]::UTF8)
[IO.File]::WriteAllText((Join-Path $pkg "使用说明.txt"), $txt, (New-Object Text.UTF8Encoding($true)))

Remove-Item -Force $zip -ErrorAction SilentlyContinue
Compress-Archive -Path (Join-Path $pkg "*") -DestinationPath $zip -CompressionLevel Optimal
Remove-Item -Recurse -Force $stageRoot -ErrorAction SilentlyContinue
$z = Get-Item $zip
$hash = (Get-FileHash $zip -Algorithm SHA256).Hash
Write-Host ("zip: {0} ({1:N0} bytes, {2:N2} MB)" -f $z.Name, $z.Length, ($z.Length / 1MB))
Write-Host "sha256: $hash"
