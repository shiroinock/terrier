# Mac アプリを Release で組み、~/Applications に入れる(`nix run .#install-app`)。
# 組み立てには、この Mac の Xcode を使う(Nix の外)。署名は ad-hoc。
# 使い方: install-app [入れる先の .app](既定は ~/Applications/Terrier.app)
set -euo pipefail

src="${TERRIER_APPLE_SRC:?apple/ の場所(flake が渡す)}"
dest="${1:-$HOME/Applications/Terrier.app}"
case "$dest" in
  /*.app) ;;
  *) echo "入れる先は、絶対パスの .app にする: $dest" >&2; exit 2 ;;
esac
# Nix のシェルの中から流されても、Xcode の SDK と道具を使う
unset SDKROOT DEVELOPER_DIR CC CXX LD
if ! xcodebuild -version >/dev/null 2>&1; then
  echo "xcodebuild が使えない。Xcode を入れて、一度開く(xcode-select -p が Xcode.app の中を指すこと)" >&2
  exit 1
fi
# よそのアプリを上書きしない
if [ -e "$dest" ]; then
  id="$(plutil -extract CFBundleIdentifier raw -o - "$dest/Contents/Info.plist" 2>/dev/null || true)"
  if [ "$id" != dev.shiroinock.terrier ]; then
    echo "$dest は terrier のアプリでないので、触らない" >&2
    exit 1
  fi
fi

work="$(mktemp -d)"
tmp="$dest.installing"
trap 'rm -rf "$work" "$tmp"' EXIT
cp -R "$src" "$work/apple"   # store の中は書けないので、写して組む
chmod -R u+w "$work/apple"
cd "$work/apple"
echo "組み立てる(初めは数分かかる)" >&2
xcodegen generate --quiet
if ! xcodebuild -project Terrier.xcodeproj -scheme Terrier -configuration Release -destination 'generic/platform=macOS' \
  -derivedDataPath "$work/build" ONLY_ACTIVE_ARCH=NO ARCHS="$(uname -m)" MARKETING_VERSION="${TERRIER_VERSION:-0}" build >"$work/log" 2>&1; then
  grep -E 'error:' "$work/log" >&2 || tail -n 30 "$work/log" >&2
  exit 1
fi

# 隣に写してから入れ替える(途中で止まっても、前のアプリを壊さない)
mkdir -p "$(dirname "$dest")"
rm -rf "$tmp"
ditto "$work/build/Build/Products/Release/Terrier.app" "$tmp"
codesign --verify --strict "$tmp"
rm -rf "$dest"
mv "$tmp" "$dest"
echo "$dest"
if pgrep -qx Terrier; then echo "開いている terrier は、開き直すと新しくなる" >&2; fi
