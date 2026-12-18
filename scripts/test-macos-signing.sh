#!/bin/bash
# Exercise release gates without a Developer ID or network access.
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/macos-signing.sh

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
APPLE_TEAM_ID=AB12345678
NOTARY_PROFILE='test'
unset SIGNING_KEYCHAIN
security() {
  echo '  1) 1111111111111111111111111111111111111111 "Developer ID Application: Example (ZZ12345678)"'
  echo '  2) 2222222222222222222222222222222222222222 "Apple Development: Example (AB12345678)"'
  echo '  3) 3333333333333333333333333333333333333333 "Developer ID Application: Example (AB12345678)"'
}
prepare_signing
test "${sign_args[*]}" = '--force --timestamp --sign 3333333333333333333333333333333333333333'
# Use the real verifier against build.sh's ad hoc signature.
codesign --verify --strict --deep dist/ScreenMesh.app
if codesign --verify --strict -R="$requirement" dist/ScreenMesh.app 2>/dev/null; then
  echo 'Developer ID check accepted an ad hoc signature' >&2
  exit 1
fi

codesign() { echo "$1" >> "$tmp/trace"; }
spctl() { echo assess >> "$tmp/trace"; [[ "$scenario" != rejected ]]; }
xcrun() {
  echo "$2" >> "$tmp/trace"
  case "$2" in
    submit)
      case "$scenario" in
        empty) return 0 ;;
        invalid) echo '{"id":"test","status":"Invalid"}' ;;
        *) echo '{"id":"test","status":"Accepted"}' ;;
      esac
      [[ "$scenario" != timeout ]] ;;
    validate) [[ "$scenario" != unticketed ]] ;;
  esac
}

for scenario in empty invalid timeout unticketed rejected accepted; do
  : > "$tmp/trace"
  # Keep errexit enabled inside notarize_dmg, including for expected failures.
  set +e
  (set -e; notarize_dmg test.dmg "$tmp/submission.json" example.dmg)
  rc=$?
  set -e
  trace=$(paste -sd ' ' "$tmp/trace")
  case "$scenario" in
    empty) expected='--force --verify submit' ;;
    invalid|timeout) expected='--force --verify submit log' ;;
    unticketed) expected='--force --verify submit staple validate' ;;
    *) expected='--force --verify submit staple validate --verify assess' ;;
  esac
  test "$trace" = "$expected"
  if [[ "$scenario" == accepted ]]; then
    test "$rc" -eq 0
  else
    test "$rc" -ne 0
  fi
  echo "Signing test passed: $scenario"
done
