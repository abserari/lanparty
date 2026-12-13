#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
ANDROID_DIR="${ROOT_DIR}/android"
OUT_DIR="${OUT_DIR:-${ROOT_DIR}/dist}"
VERSION="${VERSION:-dev}"
COMMIT="${COMMIT:-$(git -C "${ROOT_DIR}" rev-parse --short=7 HEAD 2>/dev/null || echo dev)}"
GOMOBILE_VERSION="v0.0.0-20241016134751-7ff83004ec2c"
ANDROID_TARGETS="${ANDROID_TARGETS:-android/arm64,android/amd64}"

export ANDROID_HOME="${ANDROID_HOME:-${ANDROID_SDK_ROOT:-/opt/android-sdk}}"
export ANDROID_SDK_ROOT="${ANDROID_HOME}"

if [ -z "${ANDROID_NDK_HOME:-}" ]; then
  if [ -d "${ANDROID_HOME}/ndk" ]; then
    LATEST_NDK="$(ls -1 "${ANDROID_HOME}/ndk" | sort -V | tail -n 1)"
    if [ -n "${LATEST_NDK}" ]; then
      export ANDROID_NDK_HOME="${ANDROID_HOME}/ndk/${LATEST_NDK}"
    fi
  fi
fi

if [ -z "${ANDROID_NDK_HOME:-}" ] || [ ! -d "${ANDROID_NDK_HOME}" ]; then
  echo "ANDROID_NDK_HOME is not set and no NDK was found under ${ANDROID_HOME}/ndk" >&2
  exit 1
fi

export PATH="$(go env GOPATH)/bin:${PATH}"
if ! command -v gomobile >/dev/null 2>&1 || ! command -v gobind >/dev/null 2>&1; then
  echo "Installing gomobile/gobind (${GOMOBILE_VERSION})..."
  go install "golang.org/x/mobile/cmd/gomobile@${GOMOBILE_VERSION}"
  go install "golang.org/x/mobile/cmd/gobind@${GOMOBILE_VERSION}"
fi

mkdir -p "${ANDROID_DIR}/app/libs" "${OUT_DIR}"

LDFLAGS="-s -w -X github.com/ljyloi/lanparty/internal/version.Version=${VERSION} -X github.com/ljyloi/lanparty/internal/version.Commit=${COMMIT}"

echo "Building lanparty-core.aar (${ANDROID_TARGETS}, NDK=${ANDROID_NDK_HOME})..."
(
  cd "${ROOT_DIR}"
  gomobile bind \
    -target="${ANDROID_TARGETS}" \
    -androidapi=24 \
    -javapkg=io.github.ljyloi.lanparty.core \
    -ldflags="${LDFLAGS}" \
    -o "${ANDROID_DIR}/app/libs/lanparty-core.aar" \
    ./mobile
)

VERSION_CODE="${VERSION_CODE:-1}"
if [ -x "${ANDROID_DIR}/gradlew" ]; then
  GRADLE_CMD=("${ANDROID_DIR}/gradlew")
else
  GRADLE_CMD=(gradle)
fi

echo "Building Android release APK (${VERSION})..."
(
  cd "${ANDROID_DIR}"
  "${GRADLE_CMD[@]}" --no-daemon \
    "-PlanpartyVersionName=${VERSION}" \
    "-PlanpartyVersionCode=${VERSION_CODE}" \
    :app:assembleRelease
)

APK_SRC="${ANDROID_DIR}/app/build/outputs/apk/release/app-release.apk"
if [ ! -f "${APK_SRC}" ]; then
  echo "Expected APK not found at ${APK_SRC}" >&2
  exit 1
fi

APK_DST="${OUT_DIR}/LANParty-android.apk"
cp "${APK_SRC}" "${APK_DST}"
ls -lh "${APK_DST}"
