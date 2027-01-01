#!/bin/bash
# AnsFlow Windows build (cross-compile from Linux with Go)
set -e
cd "$(dirname "$0")"
VERSION="${1:-0_1_0}"
export GOFLAGS=-mod=mod
~/workspace/tools/gopath/bin/goversioninfo -o resource.syso versioninfo.json
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 ~/workspace/tools/go/bin/go build -trimpath -ldflags="-H windowsgui" -o "AnsFlow${VERSION}.exe" .
cp "AnsFlow${VERSION}.exe" installer/app.exe
cd installer
~/workspace/tools/gopath/bin/goversioninfo -o resource.syso versioninfo.json
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 ~/workspace/tools/go/bin/go build -trimpath -ldflags="-H windowsgui" -o "../AnsFlowSetup${VERSION}.exe" .
cd ..
ls -lh "AnsFlow${VERSION}.exe" "AnsFlowSetup${VERSION}.exe"
