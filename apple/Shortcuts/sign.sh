#!/bin/sh
# terrier-inbox.unsigned.plist(ショートカットの中身)に署名して、配れる .shortcut にする。
# macOS の `shortcuts sign` が要る(署名のとき Apple のサービスに繋がる)。人が流す。
# `shortcuts sign` は入力の拡張子が .shortcut でないと読まないので、一時ファイルを経由する。
set -eu
cd "$(dirname "$0")"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
cp terrier-inbox.unsigned.plist "$tmp/terrier-inbox.shortcut"
shortcuts sign --mode anyone --input "$tmp/terrier-inbox.shortcut" --output terrier-inbox.shortcut
