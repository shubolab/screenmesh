#!/bin/bash
# Only the release packaging step on the ephemeral macOS runner needs secrets.
set -euo pipefail
cd "$(dirname "$0")/.."
: "${MACOS_CERTIFICATE_BASE64:?Missing MACOS_CERTIFICATE_BASE64 (Developer ID Application .p12)}"
: "${MACOS_CERTIFICATE_PASSWORD:?Missing MACOS_CERTIFICATE_PASSWORD}"
: "${APPLE_TEAM_ID:?Missing APPLE_TEAM_ID}"
: "${APPLE_ID:?Missing APPLE_ID}"
: "${APPLE_APP_SPECIFIC_PASSWORD:?Missing APPLE_APP_SPECIFIC_PASSWORD}"
export -n MACOS_CERTIFICATE_BASE64 MACOS_CERTIFICATE_PASSWORD APPLE_ID APPLE_APP_SPECIFIC_PASSWORD

original_umask=$(umask)
umask 077
tmp=$(mktemp -d "${RUNNER_TEMP:?}/screenmesh-sign.XXXXXXXX")
export SIGNING_KEYCHAIN="$tmp/signing.keychain-db"
export NOTARY_PROFILE=screenmesh-ci
cleanup() {
  if [[ -f "$SIGNING_KEYCHAIN" ]]; then
    security delete-keychain "$SIGNING_KEYCHAIN" || echo 'Unable to delete temporary keychain' >&2
  fi
  rm -rf "$tmp"
}
trap cleanup EXIT

password=$(openssl rand -hex 32)
security create-keychain -p "$password" "$SIGNING_KEYCHAIN"
security set-keychain-settings -lut 3600 "$SIGNING_KEYCHAIN"
security unlock-keychain -p "$password" "$SIGNING_KEYCHAIN"
printf '%s' "$MACOS_CERTIFICATE_BASE64" | base64 -D > "$tmp/signing.p12"
security import "$tmp/signing.p12" -k "$SIGNING_KEYCHAIN" -f pkcs12 -P "$MACOS_CERTIFICATE_PASSWORD" -T /usr/bin/codesign
rm "$tmp/signing.p12"
security set-key-partition-list -S apple-tool:,apple:,codesign: -s -k "$password" "$SIGNING_KEYCHAIN" > /dev/null
xcrun notarytool store-credentials "$NOTARY_PROFILE" --keychain "$SIGNING_KEYCHAIN" \
  --apple-id "$APPLE_ID" --team-id "$APPLE_TEAM_ID" --password "$APPLE_APP_SPECIFIC_PASSWORD"
umask "$original_umask"
./scripts/package-dmg.sh --release
