#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")"
export GOTOOLCHAIN=go1.27.3
root="$PWD/.build"
app="$PWD/dist/ScreenMesh.app"
contents=$app/Contents
# Don't sign leftover resources from an earlier build.
rm -rf "$app"
mkdir -p "$root/ScreenMesh.iconset" "$contents"/{Resources,Helpers,MacOS}
cp ui/Info.plist "$contents/"
cp NOTICE.txt ui/index.html "$contents/Resources/"
swift ui/icon.swift "$root/ScreenMesh.iconset"
iconutil -c icns "$root/ScreenMesh.iconset" -o "$contents/Resources/ScreenMesh.icns"
sdk=/Library/Developer/CommandLineTools/SDKs/MacOSX26.5.sdk
if [[ ! -d "$sdk" ]];then sdk=$(xcrun --show-sdk-path); fi
for arch in arm64 x86_64; do
  if [[ $arch == x86_64 ]];then goarch=amd64;else goarch=arm64;fi
  (cd engine && CGO_ENABLED=0 GOOS=linux GOARCH=$goarch go build -trimpath -ldflags '-s -w' -o "$root/node-$goarch" .)
  gzip -n -9 -c "$root/node-$goarch" > "$contents/Resources/node-$goarch.gz"
  (cd engine && CGO_ENABLED=0 GOOS=darwin GOARCH=$goarch go build -trimpath -ldflags '-s -w' -o "$root/net-$arch" .)
  if [[ ! -e "$root/ui-$arch" || ui/ScreenMesh.swift -nt "$root/ui-$arch" ]]; then
    SDKROOT="$sdk" swiftc -sdk "$sdk" -swift-version 5 -parse-as-library -target "$arch-apple-macos13.0" ui/ScreenMesh.swift -o "$root/ui-$arch"
  fi
done
lipo -create "$root/net-arm64" "$root/net-x86_64" -output "$contents/Helpers/ScreenMeshEngine"
lipo -create "$root/ui-arm64" "$root/ui-x86_64" -output "$contents/MacOS/ScreenMesh"
# Local builds use the same runtime restrictions as the distribution build.
# package-dmg.sh --release signs the staged copy with Developer ID.
bundle=$(plutil -extract CFBundleIdentifier raw "$contents/Info.plist")
codesign --force --sign - --options runtime --identifier "$bundle.engine" "$contents/Helpers/ScreenMeshEngine"
codesign --force --sign - --options runtime "$app"
codesign --verify --deep --strict --verbose=2 "$app"
file "$contents/Helpers/ScreenMeshEngine" "$contents/MacOS/ScreenMesh"
