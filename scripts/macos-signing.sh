#!/bin/bash
# Sourced by package-dmg.sh in release mode only.
prepare_signing() {
  : "${APPLE_TEAM_ID:?Set APPLE_TEAM_ID for Developer ID signing}"
  : "${NOTARY_PROFILE:?Set NOTARY_PROFILE to a notarytool keychain profile}"
  if [[ ! "$APPLE_TEAM_ID" =~ ^[A-Z0-9]{10}$ ]]; then
    echo 'Invalid Apple Team ID' >&2
    exit 1
  fi

  notary_args=(--keychain-profile "$NOTARY_PROFILE")
  sign_args=(--force --timestamp)
  local identities identity
  if [[ -n "${SIGNING_KEYCHAIN:-}" ]]; then
    identities=$(security find-identity -v -p codesigning "$SIGNING_KEYCHAIN")
    sign_args+=(--keychain "$SIGNING_KEYCHAIN")
    notary_args+=(--keychain "$SIGNING_KEYCHAIN")
  else
    identities=$(security find-identity -v -p codesigning)
  fi
  identity=$(awk -v team="($APPLE_TEAM_ID)\"" '/"Developer ID Application: / && $NF == team {print $2}' <<< "$identities")
  if [[ ! "$identity" =~ ^[0-9A-Fa-f]{40}$ ]]; then
    echo 'Expected one valid Developer ID Application identity with private key for APPLE_TEAM_ID' >&2
    exit 1
  fi
  sign_args+=(--sign "$identity")
  # Match the Developer ID Application certificate extension and the expected team.
  requirement="anchor apple generic and certificate leaf[field.1.2.840.113635.100.6.1.13] exists and certificate leaf[subject.OU] = \"$APPLE_TEAM_ID\""
}

verify_release_app() {
  local item arch details
  for item in "$1/Contents/Helpers/ScreenMeshEngine" "$1"; do
    codesign --verify --strict --all-architectures -R="$requirement" "$item"
    for arch in arm64 x86_64; do
      details=$(codesign --display --arch "$arch" --verbose=4 "$item" 2>&1)
      if ! grep -q '^Timestamp=' <<< "$details" || ! grep -q '^CodeDirectory .*flags=.*runtime' <<< "$details"; then
        echo "Missing secure timestamp or hardened runtime on $item ($arch)" >&2
        exit 1
      fi
    done
  done
}

notarize_dmg() {
  local image=$1 result=$2 identifier=$3 id status
  codesign "${sign_args[@]}" --identifier "$identifier" "$image"
  codesign --verify --strict -R="$requirement" "$image"

  # A completed request can still have status Invalid.
  local rc=0
  xcrun notarytool submit "$image" "${notary_args[@]}" --wait --timeout 30m --output-format json > "$result" || rc=$?
  id=$(plutil -extract id raw "$result" 2>/dev/null || true)
  status=$(plutil -extract status raw "$result" 2>/dev/null || true)
  echo "Notarization ${id:-unknown}: ${status:-no status} (exit $rc)"
  if [[ $rc != 0 || "$status" != Accepted || -z "$id" ]]; then
    if [[ -n "$id" ]]; then
      xcrun notarytool log "$id" "${notary_args[@]}" >&2 || true
    fi
    exit 1
  fi

  xcrun stapler staple "$image"
  xcrun stapler validate "$image"
  codesign --verify --strict -R="$requirement" "$image"
  spctl --assess --type open --context context:primary-signature --verbose=2 "$image"
}
