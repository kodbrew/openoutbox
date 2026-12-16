#!/usr/bin/env bash
# Checks that the TypeScript SDK's emitted .d.ts files compile for consumers on
# older TypeScript majors: the SDK builds with TypeScript 7, its users may not.
# The consumer is a Node server app importing the package by name, with Node's
# types (the SDK's declarations use the global fetch type) and lib checking on,
# so a declaration an older compiler cannot parse fails the check.
# The SDK must be built first (npm run build in sdk/ts). Usage:
#   scripts/check-sdk-types.sh 5.9.3 6.0.3
set -euo pipefail
cd "$(dirname "$0")/../sdk/ts"
[ -f dist/index.d.ts ] || { echo "sdk/ts/dist is missing: run npm run build in sdk/ts first"; exit 1; }
dir=$(mktemp -d .sdk-types.XXXXXX)
trap 'rm -rf "$dir"' EXIT
mkdir -p "$dir/node_modules/@openoutbox"
ln -s ../../.. "$dir/node_modules/@openoutbox/node" # the package itself, as an install would place it
cat > "$dir/consumer.mts" <<'TS'
import * as sdk from '@openoutbox/node'
export const all = [sdk]
TS
config() { # moduleResolution
  local module=esnext; [ "$1" = node16 ] && module=node16
  cat > "$dir/tsconfig.json" <<JSON
{ "compilerOptions": { "noEmit": true, "strict": true, "skipLibCheck": false,
  "target": "es2022", "lib": ["es2022"], "module": "$module", "moduleResolution": "$1",
  "types": ["node"] }, "files": ["consumer.mts"] }
JSON
}
for v in "$@"; do
  have=$(npx --yes -p "typescript@$v" tsc --version)
  [ "$have" = "Version $v" ] || { echo "wanted TypeScript $v, got: $have"; exit 1; }
  for res in bundler node16; do
    config "$res"
    echo "TypeScript $v, moduleResolution $res"
    npx --yes -p "typescript@$v" tsc -p "$dir"
  done
done
