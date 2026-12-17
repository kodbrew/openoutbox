#!/usr/bin/env bash
# Usage: gitleaks-scanned-ok.sh <scanned> [range]
# Decides whether a gitleaks run scanned enough. gitleaks counts only commits that have a text patch, so a range that
# changes nothing but images reports 0 commits. That case alone is accepted, and it fails closed:
#   - the count is an explicit 0 (a missing count means gitleaks did not finish);
#   - a range is given and has commits, none of them a merge (a merge's own changes are not shown to either tool);
#   - every changed path is an image by extension (not git's binary guess, which .gitattributes can change);
#   - git shows no text change in the range.
# Any other run that scanned no commits fails.
set -euo pipefail
scanned="${1:-}"
range="${2:-}"
if [ -n "$scanned" ] && [ "$scanned" -ge 1 ]; then
  exit 0
fi
images_only() {
  [ "$scanned" = 0 ] && [ -n "$range" ] || return 1
  [ -n "$(git rev-list "$range")" ] || return 1
  [ -z "$(git rev-list --merges "$range")" ] || return 1
  local paths
  paths="$(git log --format= --name-only --no-renames "$range" | awk 'NF')"
  [ -n "$paths" ] || return 1
  ! grep -v -i -E '\.(png|webp|jpe?g|gif|ico|avif)$' <<< "$paths" > /dev/null || return 1
  [ -z "$(git log --format= --numstat --no-renames "$range" | awk 'NF && $1 != "-"')" ] || return 1
}
if images_only; then
  echo "gitleaks: the range changes only images"
  exit 0
fi
echo "gitleaks scanned no commits"
exit 1
