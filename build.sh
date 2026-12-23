#!/bin/bash
# Builds the Android app and then PhoneRemote.exe, which carries the app inside it.
#   ./build.sh          both
#   ./build.sh windows  only the exe; its page then has no app to download
set -e
cd "$(dirname "$0")"
[ "$1" = windows ] || android/build.sh
cd windows
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -H windowsgui" -o ../PhoneRemote.exe .
echo "Built PhoneRemote.exe"
