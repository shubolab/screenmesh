#!/bin/bash
# Package the signed output of build.sh, then verify the mounted, compressed image.
set -euo pipefail
cd "$(dirname "$0")/.."

release=false
if [[ $# == 1 && $1 == --release ]]; then
  release=true
  source scripts/macos-signing.sh
  prepare_signing
  name=ScreenMesh-macOS-Universal.dmg
elif [[ $# == 0 ]]; then
  name=ScreenMesh-macOS-Universal-adhoc.dmg
  echo "Development DMG only (ad hoc signature, no notarization)" >&2
else
  echo "Usage: $0 [--release]" >&2
  exit 2
fi

app="$PWD/dist/ScreenMesh.app"
bundle=$(plutil -extract CFBundleIdentifier raw "$app/Contents/Info.plist")
version=$(plutil -extract CFBundleShortVersionString raw "$app/Contents/Info.plist")
codesign --verify --deep --strict "$app"
tmp=$(mktemp -d "$PWD/.build/dmg.XXXXXXXX")
volume="$tmp/volume"
mkdir "$volume"
attached=false
cleanup() {
  if [[ $attached == true ]]; then
    hdiutil detach "$volume" || return 1
  fi
  rm -rf "$tmp"
}
trap cleanup EXIT

hdiutil create -size 64m -fs HFS+ -volname ScreenMesh "$tmp/staging.dmg"
hdiutil attach "$tmp/staging.dmg" -nobrowse -noautoopen -mountpoint "$volume"
attached=true
staged="$volume/ScreenMesh.app"
ditto --noextattr --noqtn "$app" "$staged"
if [[ $release == true ]]; then
  codesign "${sign_args[@]}" --options runtime --identifier "$bundle.engine" "$staged/Contents/Helpers/ScreenMeshEngine"
  codesign "${sign_args[@]}" --options runtime "$staged"
  verify_release_app "$staged"
fi
ln -s /Applications "$volume/Applications"
cp "$app/Contents/Resources/ScreenMesh.icns" "$volume/.VolumeIcon.icns"
SetFile -a C "$volume"
# Finder icon positions and window geometry from the v0.4.1 installer.
cp scripts/dmg-layout.dsstore "$volume/.DS_Store"
hdiutil detach "$volume"
attached=false
hdiutil convert "$tmp/staging.dmg" -format UDZO -imagekey zlib-level=9 -o "$tmp/$name"

if [[ $release == true ]]; then
  notarize_dmg "$tmp/$name" "$tmp/submission.json" "$bundle.dmg"
fi
hdiutil verify "$tmp/$name"
hdiutil attach "$tmp/$name" -readonly -nobrowse -noautoopen -mountpoint "$volume"
attached=true
contents="$volume/ScreenMesh.app/Contents"
test "$(readlink "$volume/Applications")" = /Applications
test "$(plutil -extract CFBundleShortVersionString raw "$contents/Info.plist")" = "$version"
codesign --verify --deep --strict --verbose=2 "$staged"
if [[ $release == true ]]; then
  verify_release_app "$staged"
  spctl --assess --type execute --verbose=2 "$staged"
fi
for exe in MacOS/ScreenMesh Helpers/ScreenMeshEngine; do
  archs=$(lipo -archs "$contents/$exe")
  echo "$exe: $archs"
  lipo -verify_arch arm64 "$contents/$exe"
  lipo -verify_arch x86_64 "$contents/$exe"
done
for arch in arm64 amd64; do
  gzip -t "$contents/Resources/node-$arch.gz"
done
hdiutil detach "$volume"
attached=false
(cd "$tmp" && shasum -a 256 "$name" > "$name.sha256")
mv "$tmp/$name" "$tmp/$name.sha256" dist/
(cd dist && shasum -a 256 -c "$name.sha256")
