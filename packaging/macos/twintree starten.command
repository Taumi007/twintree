#!/bin/bash
# Double-click starts twintree in Terminal (macOS opens .command files there).
cd "$(dirname "$0")" || exit 1
# Files from the internet are quarantined; the user already allowed this
# script, so lift the flag for the program next to it.
xattr -dr com.apple.quarantine . 2>/dev/null
if [ "$(uname -m)" = "arm64" ]; then
  exec ./bin/twintree-apple-silicon "$@"
else
  exec ./bin/twintree-intel "$@"
fi
