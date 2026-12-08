#!/bin/sh
# Fixtures/library/index/ を、items/・collections/ から CLI で作り直す(人が流す。index/ はコミットする)。
set -eu
cd "$(dirname "$0")/../../../../.."   # リポジトリのルート
state="$(mktemp -d)"
trap 'rm -rf "$state"' EXIT
rm -rf apple/TerrierKit/Tests/TerrierKitTests/Fixtures/library/index
( cd cli && XDG_STATE_HOME="$state" go run ./cmd/terrier index build --root ../apple/TerrierKit/Tests/TerrierKitTests/Fixtures/library )
