#!/bin/bash
set -euo pipefail

# One-time setup helper to store Apple Notarization credentials in macOS Keychain.
# Future builds can then use APPLE_NOTARY_PROFILE without passing secrets on disk or CLI.

PROFILE="${APPLE_NOTARY_PROFILE:-codeopc-notary}"
APPLE_ID_VAL="${APPLE_ID:-}"
TEAM_ID_VAL="${APPLE_TEAM_ID:-Q35YK5Q9F3}"

usage() {
    cat <<EOF
Usage: $(basename "$0") [options]

Store Apple Developer notarization credentials in the macOS Keychain and verify access.

Options:
  --profile <name>    Keychain profile name (default: ${PROFILE})
  --apple-id <email>  Apple ID email (or set APPLE_ID env var)
  --team-id <id>      Apple Developer Team ID (default: ${TEAM_ID_VAL})
  -h, --help          Show this help

Environment variables:
  APPLE_NOTARY_PROFILE         Override default Keychain profile name
  APPLE_ID                     Apple ID email
  APPLE_TEAM_ID                Apple Developer Team ID
  APPLE_APP_SPECIFIC_PASSWORD  App-specific password from account.apple.com
                               (if unset, prompts securely in the terminal)
EOF
}

while [[ $# -gt 0 ]]; do
    case "$1" in
        --profile)
            PROFILE="${2:-}"
            shift 2
            ;;
        --apple-id)
            APPLE_ID_VAL="${2:-}"
            shift 2
            ;;
        --team-id)
            TEAM_ID_VAL="${2:-}"
            shift 2
            ;;
        -h|--help)
            usage
            exit 0
            ;;
        *)
            echo "Error: Unknown option '$1'" >&2
            usage
            exit 1
            ;;
    esac
done

if ! command -v xcrun >/dev/null 2>&1; then
    echo "Error: xcrun is required (install Xcode Command Line Tools on macOS)." >&2
    exit 1
fi

if [[ -z "${PROFILE}" || -z "${TEAM_ID_VAL}" ]]; then
    echo "Error: --profile and --team-id must not be empty." >&2
    exit 1
fi

if [[ -z "${APPLE_ID_VAL}" ]]; then
    if [[ -t 0 ]]; then
        read -r -p "Apple ID email: " APPLE_ID_VAL
    fi
fi

if [[ -z "${APPLE_ID_VAL}" ]]; then
    echo "Error: Apple ID is required (--apple-id or APPLE_ID)." >&2
    exit 1
fi

APP_PASS="${APPLE_APP_SPECIFIC_PASSWORD:-}"
if [[ -z "${APP_PASS}" ]]; then
    if [[ ! -t 0 ]]; then
        echo "Error: APPLE_APP_SPECIFIC_PASSWORD is required in non-interactive shells." >&2
        exit 1
    fi
    read -r -s -p "App-specific password (from account.apple.com) for ${APPLE_ID_VAL}: " APP_PASS
    echo ""
fi

if [[ -z "${APP_PASS}" ]]; then
    echo "Error: App-specific password must not be empty." >&2
    exit 1
fi

echo "==> Checking Developer ID certificates in login keychain..."
if ! security find-identity -v -p codesigning 2>/dev/null | grep -q "Developer ID Application:"; then
    echo "Warning: No 'Developer ID Application' certificate found yet in Keychain." >&2
    echo "         Import your .p12 certificate before building production releases." >&2
else
    security find-identity -v -p codesigning 2>/dev/null | grep "Developer ID Application:" || true
fi

echo "==> Storing Apple notarization credentials under Keychain profile '${PROFILE}'..."
xcrun notarytool store-credentials "${PROFILE}" \
    --apple-id "${APPLE_ID_VAL}" \
    --team-id "${TEAM_ID_VAL}" \
    --password "${APP_PASS}"

echo "==> Verifying Keychain profile '${PROFILE}' against Apple notarization service..."
xcrun notarytool history --keychain-profile "${PROFILE}" | head -n 12

echo "==> Done. You can now run signed & notarized builds with:"
echo "    APPLE_NOTARY_PROFILE=${PROFILE} bash apps/desktop/scripts/release.sh --env prod"
