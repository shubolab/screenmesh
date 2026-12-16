#!/bin/bash
# Reuse the same verified Linux binaries as the Universal Mac build.
set -euo pipefail
cd "$(dirname "$0")/.."
export GOTOOLCHAIN=go1.27.3
contents="$PWD/dist/ScreenMesh.app/Contents"
version=$(plutil -extract ScreenMeshVersion raw "$contents/Info.plist" 2>/dev/null || plutil -extract CFBundleShortVersionString raw "$contents/Info.plist")
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]
out="$PWD/.build/windows"
mkdir -p "$out"/{Helpers,Resources}
cp "$contents/Resources"/node-{amd64,arm64}.gz "$out/Resources/"
cp NOTICE.txt "$out/Resources/"
# PNG-compressed multi-resolution ICO, using exactly the Mac app icon artwork.
python3 - <<'PY'
import pathlib,struct
sizes=(16,32,64,128,256)
icons=['16x16','32x32','32x32@2x','128x128','256x256']
entries=struct.pack('<HHH',0,1,len(icons))
body=b''
for size,key in zip(sizes,icons):
    b=pathlib.Path(f'.build/ScreenMesh.iconset/icon_{key}.png').read_bytes()
    assert struct.unpack('>II',b[16:24])==(size,size)
    entries+=struct.pack('<BBBBHHII',size%256,size%256,0,0,1,32,len(b),6+16*len(icons)+len(body))
    body+=b
pathlib.Path('.build/ScreenMesh.ico').write_bytes(entries+body)
PY
(
  cd engine
  GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags '-s -w' -o "$out/Helpers/ScreenMeshEngine.exe" .
)
(
  cd ui
  npm ci --ignore-scripts --no-audit --no-fund
  node_modules/.bin/esbuild viewer.js --bundle --format=esm --minify --outfile=viewer.bundle.js
  go run github.com/akavel/rsrc@v0.10.2 -arch amd64 -ico ../.build/ScreenMesh.ico -o icon_windows_amd64.syso
  trap 'rm -f icon_windows_amd64.syso' EXIT
  GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -H=windowsgui -X main.version=$version" -o "$out/ScreenMesh.exe" .
  webview=$(go list -m -f '{{.Dir}}' github.com/jchv/go-webview2)
  loader=$(go list -m -f '{{.Dir}}' github.com/jchv/go-winloader)
  install -m 0644 "$webview/webviewloader/sdk/x64/WebView2Loader.dll" "$out/WebView2Loader.dll"
  vnc=node_modules/@novnc/novnc
  {
    printf '\nScreenMesh for Windows\n'
    cat "$webview/LICENSE" "$webview/webviewloader/sdk/LICENSE.txt" "$loader/LICENSE.md"
    printf '\nnoVNC 1.7.0 (unmodified library source at https://registry.npmjs.org/@novnc/novnc/-/novnc-1.7.0.tgz)\n'
    cat "$vnc/LICENSE.txt" "$vnc/AUTHORS" "$vnc/docs/LICENSE.MPL-2.0" "$vnc/vendor/pako/LICENSE"
    head -76 "$vnc/core/crypto/des.js"
  } >> "$out/Resources/NOTICE.txt"
)
for file in "$out"/{ScreenMesh.exe,Helpers/ScreenMeshEngine.exe,WebView2Loader.dll}; do
  file "$file" | grep -E 'PE32\+.*x86-64'
done
makensis -V2 -INPUTCHARSET UTF8 -DVERSION="$version" scripts/windows.nsi
name=ScreenMesh-Windows-x64-Setup.exe
(cd dist && test -s "$name" && shasum -a 256 "$name" > "$name.sha256" && shasum -a 256 -c "$name.sha256")
