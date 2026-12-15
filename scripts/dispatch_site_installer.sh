#!/bin/sh
# Dispatches a commit-pinned repository_dispatch event to abcubed3/okf-site
# when install.sh changes on main or when a v* release tag is pushed.

set -eu

TARGET_REPO="${TARGET_REPO:-abcubed3/okf-site}"
EVENT_TYPE="${EVENT_TYPE:-okf-installer-updated}"
GITHUB_API_BASE="${GITHUB_API_BASE:-https://api.github.com}"
INSTALL_SCRIPT="${INSTALL_SCRIPT:-install.sh}"
REF="${GITHUB_REF:-}"
SHA="${GITHUB_SHA:-$(git rev-parse HEAD)}"
BEFORE="${GITHUB_EVENT_BEFORE:-}"

fail() {
  echo "ERROR: $1" >&2
  exit 1
}

compute_sha256() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print tolower($1)}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print tolower($1)}'
  elif command -v openssl >/dev/null 2>&1; then
    openssl dgst -sha256 "$1" | awk '{print tolower($NF)}'
  else
    fail "No SHA-256 tool found (sha256sum, shasum, or openssl required)."
  fi
}

should_dispatch() {
  case "${REF}" in
    refs/tags/v*)
      echo "Release tag push (${REF}) detected; dispatching installer update."
      return 0
      ;;
    refs/heads/main)
      if [ -n "${BEFORE}" ] && [ "${BEFORE}" != "0000000000000000000000000000000000000000" ] \
        && git cat-file -e "${BEFORE}^{commit}" 2>/dev/null; then
        CHANGED=$(git diff --name-only "${BEFORE}" "${SHA}" -- "${INSTALL_SCRIPT}")
      else
        CHANGED=$(git diff-tree --no-commit-id --name-only -r "${SHA}" -- "${INSTALL_SCRIPT}")
      fi

      if [ -n "${CHANGED}" ]; then
        echo "${INSTALL_SCRIPT} changed on main (${BEFORE:-initial}..${SHA}); dispatching installer update."
        return 0
      fi
      echo "${INSTALL_SCRIPT} did not change on main; skipping dispatch."
      return 1
      ;;
    *)
      echo "Ref '${REF}' is neither refs/heads/main nor refs/tags/v*; skipping dispatch."
      return 1
      ;;
  esac
}

if ! should_dispatch; then
  exit 0
fi

if [ ! -f "${INSTALL_SCRIPT}" ]; then
  fail "Installer script not found at ${INSTALL_SCRIPT}."
fi

sh -n "${INSTALL_SCRIPT}" || fail "Shell syntax check failed for ${INSTALL_SCRIPT}."

case "${SHA}" in
  *[!0-9a-fA-F]*|"")
    fail "Invalid commit SHA: '${SHA}'."
    ;;
esac
if [ "${#SHA}" -ne 40 ]; then
  fail "Expected 40-character commit SHA, got '${SHA}'."
fi

if [ -z "${OKF_SITE_DISPATCH_TOKEN:-}" ]; then
  fail "OKF_SITE_DISPATCH_TOKEN is required to dispatch installer updates to ${TARGET_REPO}."
fi

SHA256=$(compute_sha256 "${INSTALL_SCRIPT}")

if command -v jq >/dev/null 2>&1; then
  PAYLOAD=$(jq -n \
    --arg event_type "${EVENT_TYPE}" \
    --arg sha "${SHA}" \
    --arg sha256 "${SHA256}" \
    --arg ref "${REF}" \
    '{event_type: $event_type, client_payload: {sha: $sha, sha256: $sha256, ref: $ref}}')
else
  PAYLOAD=$(printf '{"event_type":"%s","client_payload":{"sha":"%s","sha256":"%s","ref":"%s"}}' \
    "${EVENT_TYPE}" "${SHA}" "${SHA256}" "${REF}")
fi

echo "Dispatching ${EVENT_TYPE} to ${TARGET_REPO} (sha=${SHA}, sha256=${SHA256})..."
curl -fsS -X POST \
  -H "Accept: application/vnd.github+json" \
  -H "Authorization: Bearer ${OKF_SITE_DISPATCH_TOKEN}" \
  -H "X-GitHub-Api-Version: 2022-11-28" \
  -H "Content-Type: application/json" \
  -d "${PAYLOAD}" \
  "${GITHUB_API_BASE}/repos/${TARGET_REPO}/dispatches"

echo "Successfully dispatched ${EVENT_TYPE} to ${TARGET_REPO}."
