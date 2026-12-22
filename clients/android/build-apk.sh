#!/usr/bin/env bash
# Build pure native Teldeck Android APK (arm64-v8a) with embedded Go core engine:
# Go arm64 build -> aapt2 -> javac -> d8 -> package classes.dex + libteldeck_engine.so -> zipalign -> apksigner
set -euo pipefail
umask 022

HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
SDK_ROOT="${ANDROID_HOME:-${ANDROID_SDK_ROOT:-/root/Android/Sdk}}"
BT="$SDK_ROOT/build-tools/${ANDROID_BUILD_TOOLS_VERSION:-34.0.0}"
ANDROID_JAR="$SDK_ROOT/platforms/android-34/android.jar"

JAVAC="$(command -v javac)"
KEYTOOL="$(command -v keytool)"
JAVA="$(command -v java)"
AAPT2="$BT/aapt2"
ZIPALIGN="$BT/zipalign"
D8_JAR="$BT/lib/d8.jar"
APKSIGNER_JAR="$BT/lib/apksigner.jar"
[[ -f "$D8_JAR" ]] || D8_JAR="$BT/lib/r8.jar"

for p in "$AAPT2" "$ZIPALIGN" "$ANDROID_JAR" "$D8_JAR" "$APKSIGNER_JAR"; do
  [[ -f "$p" ]] || { echo "Missing Android SDK tool: $p" >&2; exit 1; }
done

VER=$(sed -n 's/.*android:versionName="\([^"]*\)".*/\1/p' "$HERE/AndroidManifest.xml" | head -1)
CODE=$(sed -n 's/.*android:versionCode="\([^"]*\)".*/\1/p' "$HERE/AndroidManifest.xml" | head -1)
APK_OUT="${APK_OUT:-$ROOT/dist/Teldeck-Android-arm64.apk}"
MIN_SDK=26

mkdir -p "$HERE/res/drawable" "$ROOT/dist"
if [[ ! -f "$HERE/res/drawable/ic_launcher.png" ]]; then
  cp "$ROOT/packaging/fnos/app/ui/images/icon_256.png" "$HERE/res/drawable/ic_launcher.png"
fi

ENGINE_SO="$ROOT/dist/libteldeck_engine_arm64.so"
if [[ ! -f "$ENGINE_SO" ]]; then
  echo "[0/7] Building embedded Go arm64 engine"
  (cd "$ROOT" && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w -X main.version=${VER}" -o "$ENGINE_SO" ./cmd/teldeck)
fi

OUT="$HERE/build"
KSDIR="$HERE/.keystore"
mkdir -p "$KSDIR"
KS="$KSDIR/debug.keystore"
KS_PASS_FILE="$KSDIR/keystore.pass"
rm -rf "$OUT"
mkdir -p "$OUT/classes" "$OUT/dex" "$OUT/gen"

echo "[1/7] aapt2 compile"
"$AAPT2" compile --dir "$HERE/res" -o "$OUT/compiled.flata"

echo "[2/7] aapt2 link"
"$AAPT2" link -o "$OUT/base.apk" \
  -I "$ANDROID_JAR" \
  --manifest "$HERE/AndroidManifest.xml" \
  -R "$OUT/compiled.flata" \
  --auto-add-overlay \
  --java "$OUT/gen" \
  --min-sdk-version "$MIN_SDK" --target-sdk-version 34 \
  --version-code "$CODE" --version-name "$VER"

echo "[3/7] javac"
mapfile -d '' -t SRCS < <(find "$HERE/src" "$OUT/gen" -name '*.java' -print0)
if ! JAVA_TOOL_OPTIONS="-Dfile.encoding=UTF-8" "$JAVAC" -Xlint:none -source 11 -target 11 \
    -classpath "$ANDROID_JAR" -d "$OUT/classes" "${SRCS[@]}" > "$OUT/javac.log" 2>&1; then
  cat "$OUT/javac.log" >&2
  exit 1
fi

echo "[4/7] d8 (class -> dex)"
mapfile -d '' -t CLASSES < <(find "$OUT/classes" -name '*.class' -print0)
"$JAVA" -cp "$D8_JAR" com.android.tools.r8.D8 \
  --lib "$ANDROID_JAR" --min-api "$MIN_SDK" --output "$OUT/dex" "${CLASSES[@]}"

echo "[5/7] Packaging classes.dex & libteldeck_engine.so"
python3 - "$OUT/base.apk" "$OUT/dex/classes.dex" "$ENGINE_SO" <<'PY'
import sys, zipfile, shutil
apk, dex, so = sys.argv[1], sys.argv[2], sys.argv[3]
tmp = apk + ".tmp"
with zipfile.ZipFile(apk, "r") as zin, zipfile.ZipFile(tmp, "w") as zout:
    for item in zin.infolist():
        zout.writestr(item, zin.read(item.filename))
    zout.write(dex, "classes.dex", compress_type=zipfile.ZIP_DEFLATED)
    # Uncompressed & 4K page-aligned via zipalign -p so Android extractNativeLibs=true / linker handles cleanly
    with open(so, "rb") as f:
        info = zipfile.ZipInfo("lib/arm64-v8a/libteldeck_engine.so")
        info.compress_type = zipfile.ZIP_STORED
        info.external_attr = 0o755 << 16
        zout.writestr(info, f.read())
shutil.move(tmp, apk)
PY

echo "[6/7] zipalign"
"$ZIPALIGN" -f -p 4 "$OUT/base.apk" "$OUT/aligned.apk"

echo "[7/7] apksigner"
if [[ ! -f "$KS" ]]; then
  python3 -c 'import secrets; print(secrets.token_hex(16))' > "$KS_PASS_FILE"
  chmod 600 "$KS_PASS_FILE"
  "$KEYTOOL" -genkeypair -keystore "$KS" -alias teldeck \
    -keyalg RSA -keysize 2048 -validity 10000 \
    -storepass:file "$KS_PASS_FILE" -keypass:file "$KS_PASS_FILE" \
    -dname "CN=Teldeck Android"
fi
"$JAVA" -jar "$APKSIGNER_JAR" sign \
  --ks "$KS" \
  --ks-pass "file:$KS_PASS_FILE" \
  --min-sdk-version "$MIN_SDK" \
  --out "$APK_OUT" "$OUT/aligned.apk"
"$JAVA" -jar "$APKSIGNER_JAR" verify "$APK_OUT" >/dev/null
rm -rf "$OUT"
echo "OK -> $APK_OUT"
