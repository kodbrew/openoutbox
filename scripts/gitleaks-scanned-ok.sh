#!/usr/bin/env bash
# Usage: gitleaks-scanned-ok.sh <scanned> [range]
# Decides whether a gitleaks run scanned enough. gitleaks counts only commits that have a text patch, so a range that
# changes nothing but binary files (an image) reports 0 commits. That case alone is accepted: the range is given, has
# commits, and every changed file is binary. Any other run that scanned no commits fails.
set -euo pipefail
scanned="${1:-}"
range="${2:-}"
if [ -n "$scanned" ] && [ "$scanned" -ge 1 ]; then
  exit 0
fi
# A missing count means gitleaks did not finish its scan; only an explicit 0 can be the binary-only case.
if [ "$scanned" = 0 ] && [ -n "$range" ] && [ -n "$(git rev-list "$range")" ] && [ -z "$(git log --format= --numstat "$range" | awk 'NF && $1 != "-"')" ]; then
  echo "gitleaks: the range changes only binary files"
  exit 0
fi
echo "gitleaks scanned no commits"
exit 1
