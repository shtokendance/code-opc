#!/bin/bash
set -euo pipefail

# Standalone macOS signature, Hardened Runtime, notarization ticket, and Gatekeeper verification helper.
# Accepts a .app bundle, a .dmg installer, or a directory containing build artifacts.

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DESKTOP_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"

TARGET_PATH=""
REQUIRE_DEV_ID=0
REQUIRE_NOTARIZATION=0
EXPECTED_TEAM_ID=""

usage() {
    cat <<EOF
Usage: $(basename "$0") [<path-to-.app|.dmg|dir>] [options]

Verify macOS code signing, Hardened Runtime, notarization staple ticket, and Gatekeeper status.
If no path is passed, defaults to apps/desktop/dist/release (if present) or apps/desktop/dist.

Options:
  --require-dev-id         Require 'Developer ID Application:' signature and Hardened Runtime
  --require-notarization   Implies --require-dev-id; also require valid Apple staple ticket and spctl acceptance
  --team-id <id>           Verify TeamIdentifier matches <id> on signed artifacts
  -h, --help               Show this help

Examples:
  bash scripts/verify-macos-signing.sh dist/release --require-notarization
  bash scripts/verify-macos-signing.sh dist/CodeOPC.app --require-dev-id
  bash scripts/verify-macos-signing.sh dist/CodeOPC.app
EOF
}

while [[ $# -gt 0 ]]; do
    case "$1" in
        --require-dev-id)
            REQUIRE_DEV_ID=1
            shift
            ;;
        --require-notarization)
            REQUIRE_NOTARIZATION=1
            REQUIRE_DEV_ID=1
            shift
            ;;
        --team-id)
            EXPECTED_TEAM_ID="${2:-}"
            shift 2
            ;;
        -h|--help)
            usage
            exit 0
            ;;
        -*)
            echo "Error: Unknown option '$1'" >&2
            usage
            exit 1
            ;;
        *)
            if [[ -n "${TARGET_PATH}" ]]; then
                echo "Error: Unexpected extra positional argument '$1'" >&2
                usage
                exit 1
            fi
            TARGET_PATH="$1"
            shift
            ;;
    esac
done

if [[ -z "${TARGET_PATH}" ]]; then
    if [[ -d "${DESKTOP_DIR}/dist/release" ]]; then
        TARGET_PATH="${DESKTOP_DIR}/dist/release"
    else
        TARGET_PATH="${DESKTOP_DIR}/dist"
    fi
fi

if [[ ! -e "${TARGET_PATH}" ]]; then
    echo "Error: Target path does not exist: ${TARGET_PATH}" >&2
    exit 1
fi

APP_PATH=""
DMG_PATHS=()

if [[ -d "${TARGET_PATH}" && "${TARGET_PATH}" == *.app ]]; then
    APP_PATH="${TARGET_PATH}"
elif [[ -f "${TARGET_PATH}" && "${TARGET_PATH}" == *.dmg ]]; then
    DMG_PATHS=("${TARGET_PATH}")
elif [[ -d "${TARGET_PATH}" ]]; then
    if [[ -d "${TARGET_PATH}/CodeOPC.app" ]]; then
        APP_PATH="${TARGET_PATH}/CodeOPC.app"
    else
        shopt -s nullglob
        app_candidates=("${TARGET_PATH}"/*.app)
        shopt -u nullglob
        if [[ ${#app_candidates[@]} -gt 0 ]]; then
            APP_PATH="${app_candidates[0]}"
        fi
    fi

    shopt -s nullglob
    dmg_candidates=("${TARGET_PATH}"/*.dmg)
    shopt -u nullglob
    if [[ ${#dmg_candidates[@]} -gt 0 ]]; then
        DMG_PATHS=("${dmg_candidates[@]}")
    fi
else
    echo "Error: Unsupported target (expected .app bundle, .dmg file, or directory): ${TARGET_PATH}" >&2
    exit 1
fi

if [[ -z "${APP_PATH}" && ${#DMG_PATHS[@]} -eq 0 ]]; then
    echo "Error: No .app bundle or .dmg found under: ${TARGET_PATH}" >&2
    exit 1
fi

check_dev_id_and_team() {
    local target="$1"
    local require_runtime="$2"
    local details
    details="$(codesign -dvvv "${target}" 2>&1)"

    echo "--- [codesign -dvvv] ${target} ---"
    echo "${details}" | grep -E '^(Executable|Identifier|Format|CodeDirectory|Authority|TeamIdentifier|Timestamp|Signature)=' || echo "${details}"

    if [[ "${REQUIRE_DEV_ID}" == "1" ]]; then
        if ! echo "${details}" | grep -q "Authority=Developer ID Application:"; then
            echo "Error: ${target} is NOT signed with a 'Developer ID Application' certificate." >&2
            return 1
        fi
        if [[ "${require_runtime}" == "1" ]]; then
            if ! echo "${details}" | grep -qE '^CodeDirectory .*flags=.*\((.*,)?runtime(,.*)?\)'; then
                echo "Error: ${target} does not have Hardened Runtime enabled (missing 'runtime' flag)." >&2
                return 1
            fi
        fi
    fi

    if [[ -n "${EXPECTED_TEAM_ID}" ]]; then
        if ! echo "${details}" | grep -q "^TeamIdentifier=${EXPECTED_TEAM_ID}\$"; then
            echo "Error: ${target} TeamIdentifier does not match '${EXPECTED_TEAM_ID}'." >&2
            return 1
        fi
    fi
    return 0
}

verify_app() {
    local app="$1"
    echo "==> Verifying App Bundle: ${app}"
    check_dev_id_and_team "${app}" 1

    echo "--- [codesign --verify --deep --strict] ${app} ---"
    codesign --verify --deep --strict --verbose=2 "${app}"

    if [[ "${REQUIRE_NOTARIZATION}" == "1" ]]; then
        echo "--- [xcrun stapler validate] ${app} ---"
        xcrun stapler validate "${app}"

        echo "--- [spctl -a -vvv -t exec] ${app} ---"
        local spctl_out
        if ! spctl_out="$(spctl -a -vvv -t exec "${app}" 2>&1)"; then
            echo "${spctl_out}" >&2
            echo "Error: Gatekeeper (spctl) rejected ${app}." >&2
            return 1
        fi
        echo "${spctl_out}"
        if ! echo "${spctl_out}" | grep -qi "accepted"; then
            echo "Error: Gatekeeper output did not confirm 'accepted' for ${app}." >&2
            return 1
        fi
    else
        echo "--- [informational stapler/spctl check (not enforced without --require-notarization)] ---"
        xcrun stapler validate "${app}" 2>&1 || true
        spctl -a -vvv -t exec "${app}" 2>&1 || true
    fi
}

verify_dmg() {
    local dmg="$1"
    echo "==> Verifying DMG Installer: ${dmg}"
    check_dev_id_and_team "${dmg}" 0

    echo "--- [codesign --verify --strict] ${dmg} ---"
    codesign --verify --strict --verbose=2 "${dmg}"

    if [[ "${REQUIRE_NOTARIZATION}" == "1" ]]; then
        echo "--- [xcrun stapler validate] ${dmg} ---"
        xcrun stapler validate "${dmg}"

        echo "--- [spctl -a -vvv -t open --context context:primary-signature] ${dmg} ---"
        local spctl_out
        if ! spctl_out="$(spctl -a -vvv -t open --context context:primary-signature "${dmg}" 2>&1)"; then
            echo "${spctl_out}" >&2
            echo "Error: Gatekeeper (spctl) rejected ${dmg}." >&2
            return 1
        fi
        echo "${spctl_out}"
        if ! echo "${spctl_out}" | grep -qi "accepted"; then
            echo "Error: Gatekeeper output did not confirm 'accepted' for ${dmg}." >&2
            return 1
        fi
    else
        echo "--- [informational stapler check (not enforced without --require-notarization)] ---"
        xcrun stapler validate "${dmg}" 2>&1 || true
    fi
}

if [[ -n "${APP_PATH}" ]]; then
    verify_app "${APP_PATH}"
fi

for dmg in "${DMG_PATHS[@]+"${DMG_PATHS[@]}"}"; do
    verify_dmg "${dmg}"
done

echo "==> Verification passed!"
