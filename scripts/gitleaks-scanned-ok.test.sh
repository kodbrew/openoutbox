#!/usr/bin/env bash
# Tests scripts/gitleaks-scanned-ok.sh against a throwaway repository: a binary-only range with 0 scanned passes; a
# text range with 0 scanned, an empty range, a missing count and a run without a range fail; a positive count passes.
set -euo pipefail
script="$(cd "$(dirname "$0")" && pwd)/gitleaks-scanned-ok.sh"
dir="$(mktemp -d)"
trap 'rm -rf "$dir"' EXIT
cd "$dir"
git init -q
git config user.name test && git config user.email test@example.invalid
echo base > a.txt && git add a.txt && git commit -q -m base
base=$(git rev-parse HEAD)
printf '\x00\x01\x02' > image.webp && git add image.webp && git commit -q -m image
binary=$(git rev-parse HEAD)
echo text >> a.txt && git add a.txt && git commit -q -m text
text=$(git rev-parse HEAD)

fails=0
expect() { # expect <0|1> <description> <args...>
  local want=$1 what=$2; shift 2
  if "$script" "$@" > /dev/null; then got=0; else got=1; fi
  if [ "$got" = "$want" ]; then echo "ok   $what"; else echo "FAIL $what (exit $got, want $want)"; fails=1; fi
}
expect 0 "binary-only range, 0 scanned"       0 "$base..$binary"
expect 1 "text range, 0 scanned"              0 "$binary..$text"
expect 1 "mixed range, 0 scanned"             0 "$base..$text"
expect 1 "empty range, 0 scanned"             0 "$text..$text"
expect 1 "no range (full history), 0 scanned" 0
expect 1 "no count"                           ""  "$base..$binary"
expect 0 "text range, 1 scanned"              1 "$binary..$text"
exit $fails
