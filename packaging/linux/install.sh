#!/usr/bin/env sh
set -eu

PREFIX="${PREFIX:-/usr/local}"
BIN_DIR="${PREFIX}/bin"
APP_DIR="${PREFIX}/share/applications"
ICON_DIR="${PREFIX}/share/icons/hicolor/scalable/apps"

SCRIPT_DIR="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"

echo "Installing TurboDM to ${PREFIX}..."
mkdir -p "${BIN_DIR}" "${APP_DIR}" "${ICON_DIR}"

if [ -f "${SCRIPT_DIR}/turbodm" ]; then
    install -m 0755 "${SCRIPT_DIR}/turbodm" "${BIN_DIR}/turbodm"
elif [ -f "${SCRIPT_DIR}/bin/turbodm" ]; then
    install -m 0755 "${SCRIPT_DIR}/bin/turbodm" "${BIN_DIR}/turbodm"
else
    echo "Error: turbodm binary not found next to install.sh" >&2
    exit 1
fi

if [ -f "${SCRIPT_DIR}/turbodm.desktop" ]; then
    install -m 0644 "${SCRIPT_DIR}/turbodm.desktop" "${APP_DIR}/turbodm.desktop"
fi
if [ -f "${SCRIPT_DIR}/turbodm.svg" ]; then
    install -m 0644 "${SCRIPT_DIR}/turbodm.svg" "${ICON_DIR}/turbodm.svg"
fi

echo "TurboDM installed! Run 'turbodm' or launch it from your application menu."
