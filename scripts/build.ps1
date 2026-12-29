#Requires -Version 5.1
# hq-IPlauncher 构建脚本（Windows PowerShell）
$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root
New-Item -ItemType Directory -Force -Path dist | Out-Null
$env:CGO_ENABLED = "0"
$ldflags = "-s -w"

Write-Host "==> Windows amd64 桌面端（单文件 GUI）"
$env:GOOS = "windows"
$env:GOARCH = "amd64"
go build -trimpath -ldflags "$ldflags -H windowsgui" -o dist/hq-IPlauncher.exe ./cmd/hq-IPlauncher

Write-Host "==> Linux amd64 中转服务端"
$env:GOOS = "linux"
$env:GOARCH = "amd64"
go build -trimpath -ldflags "$ldflags" -o dist/hq-IPlauncher-server_linux_amd64 ./cmd/hq-IPlauncher-server

Write-Host "==> Linux arm64 中转服务端"
$env:GOARCH = "arm64"
go build -trimpath -ldflags "$ldflags" -o dist/hq-IPlauncher-server_linux_arm64 ./cmd/hq-IPlauncher-server

Remove-Item Env:GOOS, Env:GOARCH -ErrorAction SilentlyContinue

$lines = @()
Get-ChildItem dist -File | Where-Object { $_.Name -notlike "*.txt" } | Sort-Object Name | ForEach-Object {
    $hash = (Get-FileHash $_.FullName -Algorithm SHA256).Hash.ToLower()
    $lines += "$hash  $($_.Name)"
}
$lines | Set-Content -Encoding ASCII dist/sha256sums.txt
Write-Host "==> 产物已生成于 dist/，校验和写入 dist/sha256sums.txt"
Get-ChildItem dist | Select-Object Name, Length
