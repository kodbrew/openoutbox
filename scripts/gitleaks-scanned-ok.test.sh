#!/usr/bin/env bash
# Tests scripts/gitleaks-scanned-ok.sh against a throwaway repository. Only an image-only range with an explicit 0
# passes the zero case; text, mixed, empty, merge, non-image binary and .gitattributes tricks all fail.
set -euo pipefail
script="$(cd "$(dirname "$0")" && pwd)/gitleaks-scanned-ok.sh"
dir="$(mktemp -d)"
trap 'rm -rf "$dir"' EXIT
cd "$dir"
git init -q -b main
git config user.name test && git config user.email test@example.invalid
echo base > a.txt && git add a.txt && git commit -q -m base
base=$(git rev-parse HEAD)
printf '\x00\x01\x02' > image.webp && git add image.webp && git commit -q -m image
image=$(git rev-parse HEAD)
echo text >> a.txt && git add a.txt && git commit -q -m text
text=$(git rev-parse HEAD)
printf '\x00\x03' > blob.bin && git add blob.bin && git commit -q -m "binary, not an image"
blob=$(git rev-parse HEAD)
printf 'secret.txt binary\n' > .gitattributes && echo token > secret.txt && git add .gitattributes secret.txt && git commit -q -m attributes
attrs=$(git rev-parse HEAD)
git checkout -q -b side "$attrs"
printf '\x00\x04' > other.png && git add other.png && git commit -q -m "side image"
git checkout -q main
git merge -q --no-ff --no-commit side > /dev/null && echo evil > merge.txt && git add merge.txt && git commit -q -m "merge with its own change"
merge=$(git rev-parse HEAD)

fails=0
expect() { # expect <0|1> <description> <args...>
  local want=$1 what=$2; shift 2
  if "$script" "$@" > /dev/null; then got=0; else got=1; fi
  if [ "$got" = "$want" ]; then echo "ok   $what"; else echo "FAIL $what (exit $got, want $want)"; fails=1; fi
}
expect 0 "image-only range, 0 scanned"         0  "$base..$image"
expect 1 "text range, 0 scanned"               0  "$image..$text"
expect 1 "mixed range, 0 scanned"              0  "$base..$text"
expect 1 "empty range, 0 scanned"              0  "$text..$text"
expect 1 "no range (full history), 0 scanned"  0
expect 1 "no count"                            "" "$base..$image"
expect 1 "binary that is not an image"         0  "$text..$blob"
expect 1 ".gitattributes marks text as binary" 0  "$blob..$attrs"
expect 1 "range with a merge commit"           0  "$attrs..$merge"
expect 0 "text range, 1 scanned"               1  "$image..$text"
exit $fails
