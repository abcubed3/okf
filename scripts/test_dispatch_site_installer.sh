#!/bin/sh
# Offline tests for scripts/dispatch_site_installer.sh using a local curl shim.

set -eu

SCRIPT_DIR=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
REPO_ROOT=$(CDPATH='' cd -- "${SCRIPT_DIR}/.." && pwd)
DISPATCH_SCRIPT="${REPO_ROOT}/scripts/dispatch_site_installer.sh"

WORK_DIR=$(mktemp -d)
clean_up() {
  rm -rf "${WORK_DIR}"
}
trap clean_up EXIT INT TERM

fail() {
  echo "FAIL: $1" >&2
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
    fail "Test host has no SHA-256 tool"
  fi
}

create_curl_shim() {
  shim_dir="$1"
  out_dir="$2"
  exit_code="${3:-0}"
  mkdir -p "${shim_dir}" "${out_dir}"
  cat > "${shim_dir}/curl" <<EOF
#!/bin/sh
set -eu
URL=""
DATA=""
while [ \$# -gt 0 ]; do
  case "\$1" in
    -d)
      DATA="\$2"
      shift 2
      ;;
    -H|-X)
      shift 2
      ;;
    http://*|https://*)
      URL="\$1"
      shift
      ;;
    *)
      shift
      ;;
  esac
done
printf '%s\n' "\${URL}" > "${out_dir}/url.txt"
printf '%s\n' "\${DATA}" > "${out_dir}/payload.json"
exit ${exit_code}
EOF
  chmod +x "${shim_dir}/curl"
}

# Build a fixture git repo with 3 commits:
# C1: initial install.sh + README.md
# C2: README.md only change (install.sh unchanged)
# C3: install.sh change
FIXTURE_REPO="${WORK_DIR}/repo"
mkdir -p "${FIXTURE_REPO}"
(
  cd "${FIXTURE_REPO}"
  git init -q
  git config user.name "Test User"
  git config user.email "test@example.com"
  printf '#!/bin/sh\necho "v1"\n' > install.sh
  printf 'readme v1\n' > README.md
  git add install.sh README.md
  git commit -q -m "initial"
)
C1=$(git -C "${FIXTURE_REPO}" rev-parse HEAD)

(
  cd "${FIXTURE_REPO}"
  printf 'readme v2\n' > README.md
  git add README.md
  git commit -q -m "docs only"
)
C2=$(git -C "${FIXTURE_REPO}" rev-parse HEAD)

(
  cd "${FIXTURE_REPO}"
  printf '#!/bin/sh\necho "v2"\n' > install.sh
  git add install.sh
  git commit -q -m "update installer"
)
C3=$(git -C "${FIXTURE_REPO}" rev-parse HEAD)

# --- Test 1: main push with install.sh changed dispatches exact sha & sha256 ---
T1="${WORK_DIR}/t1"
create_curl_shim "${T1}/shim" "${T1}/out" 0
EXPECTED_HASH=$(compute_sha256 "${FIXTURE_REPO}/install.sh")
(
  cd "${FIXTURE_REPO}"
  PATH="${T1}/shim:${PATH}" \
  GITHUB_REF="refs/heads/main" \
  GITHUB_SHA="${C3}" \
  GITHUB_EVENT_BEFORE="${C2}" \
  OKF_SITE_DISPATCH_TOKEN="test-token" \
    sh "${DISPATCH_SCRIPT}" >"${T1}/stdout.log" 2>&1
) || fail "Test 1: dispatch failed: $(cat "${T1}/stdout.log")"

[ -f "${T1}/out/payload.json" ] || fail "Test 1: expected curl to be called"
[ "$(cat "${T1}/out/url.txt")" = "https://api.github.com/repos/abcubed3/okf-site/dispatches" ] \
  || fail "Test 1: unexpected dispatch URL: $(cat "${T1}/out/url.txt")"
[ "$(jq -r '.event_type' "${T1}/out/payload.json")" = "okf-installer-updated" ] \
  || fail "Test 1: unexpected event_type"
[ "$(jq -r '.client_payload.sha' "${T1}/out/payload.json")" = "${C3}" ] \
  || fail "Test 1: sha mismatch"
[ "$(jq -r '.client_payload.sha256' "${T1}/out/payload.json")" = "${EXPECTED_HASH}" ] \
  || fail "Test 1: sha256 mismatch"
echo "PASS: Test 1 (main push with install.sh change dispatches)"

# --- Test 2: main push without install.sh change skips dispatch ---
T2="${WORK_DIR}/t2"
create_curl_shim "${T2}/shim" "${T2}/out" 0
(
  cd "${FIXTURE_REPO}"
  git checkout -q "${C2}"
  PATH="${T2}/shim:${PATH}" \
  GITHUB_REF="refs/heads/main" \
  GITHUB_SHA="${C2}" \
  GITHUB_EVENT_BEFORE="${C1}" \
  OKF_SITE_DISPATCH_TOKEN="" \
    sh "${DISPATCH_SCRIPT}" >"${T2}/stdout.log" 2>&1
) || fail "Test 2: unexpected non-zero exit: $(cat "${T2}/stdout.log")"

if [ -f "${T2}/out/payload.json" ]; then
  fail "Test 2: dispatch should not have been called when install.sh was unchanged"
fi
echo "PASS: Test 2 (main push without install.sh change skips dispatch)"

# --- Test 3: v* tag push always dispatches even when install.sh unchanged in commit ---
T3="${WORK_DIR}/t3"
create_curl_shim "${T3}/shim" "${T3}/out" 0
C2_HASH=$(compute_sha256 "${FIXTURE_REPO}/install.sh")
(
  cd "${FIXTURE_REPO}"
  PATH="${T3}/shim:${PATH}" \
  GITHUB_REF="refs/tags/v1.2.3" \
  GITHUB_SHA="${C2}" \
  GITHUB_EVENT_BEFORE="${C1}" \
  OKF_SITE_DISPATCH_TOKEN="test-token" \
    sh "${DISPATCH_SCRIPT}" >"${T3}/stdout.log" 2>&1
) || fail "Test 3: tag dispatch failed: $(cat "${T3}/stdout.log")"

[ "$(jq -r '.client_payload.sha' "${T3}/out/payload.json")" = "${C2}" ] \
  || fail "Test 3: tag dispatch sha mismatch"
[ "$(jq -r '.client_payload.sha256' "${T3}/out/payload.json")" = "${C2_HASH}" ] \
  || fail "Test 3: tag dispatch sha256 mismatch"
echo "PASS: Test 3 (v* tag push dispatches)"

# --- Test 4: Missing token fails closed when dispatch is required ---
T4="${WORK_DIR}/t4"
create_curl_shim "${T4}/shim" "${T4}/out" 0
if (
  cd "${FIXTURE_REPO}"
  PATH="${T4}/shim:${PATH}" \
  GITHUB_REF="refs/tags/v1.2.3" \
  GITHUB_SHA="${C2}" \
  OKF_SITE_DISPATCH_TOKEN="" \
    sh "${DISPATCH_SCRIPT}" >"${T4}/stdout.log" 2>&1
); then
  fail "Test 4: expected failure when OKF_SITE_DISPATCH_TOKEN is missing"
fi
grep -q "OKF_SITE_DISPATCH_TOKEN is required" "${T4}/stdout.log" \
  || fail "Test 4: missing clear error message: $(cat "${T4}/stdout.log")"
echo "PASS: Test 4 (missing token fails closed)"

# --- Test 5: HTTP error from GitHub API fails closed ---
T5="${WORK_DIR}/t5"
create_curl_shim "${T5}/shim" "${T5}/out" 22
if (
  cd "${FIXTURE_REPO}"
  PATH="${T5}/shim:${PATH}" \
  GITHUB_REF="refs/tags/v1.2.3" \
  GITHUB_SHA="${C2}" \
  OKF_SITE_DISPATCH_TOKEN="test-token" \
    sh "${DISPATCH_SCRIPT}" >"${T5}/stdout.log" 2>&1
); then
  fail "Test 5: expected failure on curl HTTP error"
fi
echo "PASS: Test 5 (HTTP error fails closed)"

echo "All dispatch_site_installer.sh tests passed."
