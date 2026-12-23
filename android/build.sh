#!/bin/bash
# Builds windows/web/phone-remote.apk. Needs a JDK (11 or newer) and the Android SDK
# with platform 35 and build-tools 35.0.1. No Gradle.
#
# SIGNING_KEY   keystore file (default: android/signing.jks, created on first use)
# SIGNING_PASS  its password  (required)
#
# Android only installs an update over an app signed with the same key, so keep the
# key safe, and never commit it.
set -e
cd "$(dirname "$0")"
: "${SIGNING_PASS:?Set SIGNING_PASS to the password for your signing key (6 or more characters)}"
export SIGNING_PASS
SIGNING_KEY=${SIGNING_KEY:-signing.jks}
JAR=${ANDROID_JAR:-$ANDROID_HOME/platforms/android-35/android.jar}
BT=${BUILD_TOOLS:-$ANDROID_HOME/build-tools/35.0.1}
rm -rf out; mkdir -p out/classes
"$BT/aapt2" compile --dir res -o out/res.zip
"$BT/aapt2" link -o out/base.apk -I "$JAR" --manifest AndroidManifest.xml out/res.zip
javac -source 11 -target 11 -Xlint:-options -cp "$JAR" -d out/classes $(find src -name '*.java')
"$BT/d8" --release --min-api 26 --lib "$JAR" --output out $(find out/classes -name '*.class')
(cd out && zip -q base.apk classes.dex)
"$BT/zipalign" -f 4 out/base.apk out/aligned.apk
[ -f "$SIGNING_KEY" ] || keytool -genkeypair -keystore "$SIGNING_KEY" -storepass:env SIGNING_PASS -alias app -keyalg RSA -keysize 2048 -validity 20000 -dname "CN=Phone Remote"
"$BT/apksigner" sign --ks "$SIGNING_KEY" --ks-pass env:SIGNING_PASS --v4-signing-enabled false --out ../windows/web/phone-remote.apk out/aligned.apk
rm -rf out
echo "Built windows/web/phone-remote.apk"
