#!/usr/bin/env bash
# Signs the release APKs that Gradle built, in every app module, and checks
# them. Used by .github/workflows/android-release.yml.
#
# Usage: android-sign.sh <version> <version code> <output folder>
#
# Takes the key from KEYSTORE_BASE64, KEYSTORE_PASSWORD, KEY_ALIAS and
# KEY_PASSWORD (optional; the keystore's password when empty). The key only
# exists as a file while this runs, outside the repository.
set -euo pipefail

version=$1 code=$2 out=$3
: "${KEYSTORE_BASE64:?}" "${KEYSTORE_PASSWORD:?}" "${KEY_ALIAS:?}"
export KEYSTORE_PASSWORD KEY_PASSWORD=${KEY_PASSWORD:-$KEYSTORE_PASSWORD}
tools=$(find "${ANDROID_HOME:?}/build-tools" -mindepth 1 -maxdepth 1 | sort -V | tail -1)

keys=$(mktemp -d)
trap 'rm -rf "$keys"' EXIT
base64 -di <<< "$KEYSTORE_BASE64" > "$keys/release.keystore"
unset KEYSTORE_BASE64

fail() { echo "::error::$1"; exit 1; }

mkdir -p "$out"
count=0
while IFS= read -r -d '' apk; do
  # ./tv/app/build/outputs/apk/free/release/app-free-release-unsigned.apk
  # becomes tv-app-free-1.2.3.apk.
  module=${apk%%/build/outputs/apk/*}
  module=${module#.}
  module=${module#/}
  name=$(basename "$apk" .apk)
  name=${name%-unsigned}
  name=${name%-release}
  name=${name#"${module##*/}"}
  name=${name#-}
  name=${module//\//-}${module:+${name:+-}}$name-$version.apk
  [ ! -e "$out/$name" ] || fail "Two APKs would both be called $name."

  # Replaces any signature that Gradle put on it, such as the debug key's.
  "$tools/apksigner" sign --ks "$keys/release.keystore" --ks-key-alias "$KEY_ALIAS" \
    --ks-pass env:KEYSTORE_PASSWORD --key-pass env:KEY_PASSWORD \
    --v4-signing-enabled false --out "$out/$name" "$apk"
  "$tools/apksigner" verify "$out/$name"

  badging=$("$tools/aapt2" dump badging "$out/$name")
  badging=${badging%%$'\n'*}
  if [[ $badging != *" versionCode='$code' "* || $badging != *" versionName='$version' "* ]]; then
    fail "$apk was not built as version $version ($code). Its build.gradle must use the versionName and versionCode properties; see android-release.yml."
  fi
  echo "Signed $name"
  count=$((count + 1))
done < <(find . -path '*/build/outputs/apk/*' -path '*/release/*.apk' -print0 | sort -z)

[ "$count" -gt 0 ] || fail "The build made no release APKs."
