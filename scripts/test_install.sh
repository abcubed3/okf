#!/bin/sh
# Offline tests for install.sh checksum verification.
# Uses a local curl shim so no network access is required.

set -e

SCRIPT_DIR=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
REPO_ROOT=$(CDPATH='' cd -- "${SCRIPT_DIR}/.." && pwd)
INSTALL_SCRIPT="${REPO_ROOT}/install.sh"

# Detect OS/ARCH matching install.sh so we construct the expected tarball name
OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "${OS}" in
  darwin) OS="darwin" ;;
  linux) OS="linux" ;;
  mingw*|msys*|cygwin*) OS="windows" ;;
  *) echo "Unsupported OS for test: ${OS}" >&2; exit 1 ;;
esac

ARCH="$(uname -m)"
case "${ARCH}" in
  x86_64|amd64) ARCH="amd64" ;;
  arm64|aarch64) ARCH="arm64" ;;
  *) echo "Unsupported ARCH for test: ${ARCH}" >&2; exit 1 ;;
esac

if [ "${OS}" = "windows" ]; then
  BINARY_EXE="okf.exe"
  EXT="zip"
else
  BINARY_EXE="okf"
  EXT="tar.gz"
fi

VERSION="9.9.9"
TAG="v${VERSION}"
TARBALL="okf_${VERSION}_${OS}_${ARCH}.${EXT}"

WORK_DIR=$(mktemp -d)
clean_up() {
  rm -rf "${WORK_DIR}"
}
trap clean_up EXIT INT TERM

fail() {
  echo "FAIL: $1" >&2
  exit 1
}

# Create a fake release archive containing a dummy okf binary
build_fixture_archive() {
  dest_dir="$1"
  payload_dir="${dest_dir}/payload"
  mkdir -p "${payload_dir}" "${dest_dir}/releases"
  cat > "${payload_dir}/${BINARY_EXE}" <<'EOF'
#!/bin/sh
echo "okf test binary"
EOF
  chmod +x "${payload_dir}/${BINARY_EXE}"
  tar -czf "${dest_dir}/releases/${TARBALL}" -C "${payload_dir}" "${BINARY_EXE}"
}

# Create a local curl shim that serves files from $dest_dir/releases and logs requests
create_curl_shim() {
  shim_dir="$1"
  releases_dir="$2"
  log_file="$3"
  mkdir -p "${shim_dir}"
  cat > "${shim_dir}/curl" <<EOF
#!/bin/sh
set -e
OUT=""
URL=""
IS_POST=0
while [ \$# -gt 0 ]; do
  case "\$1" in
    -o)
      OUT="\$2"
      shift 2
      ;;
    -X)
      if [ "\$2" = "POST" ]; then
        IS_POST=1
      fi
      shift 2
      ;;
    -H|-d)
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

if [ "\${IS_POST}" -eq 1 ]; then
  exit 0
fi

printf '%s\n' "\${URL}" >> "${log_file}"
FILE_NAME=\$(basename "\${URL}")
SRC="${releases_dir}/\${FILE_NAME}"
if [ ! -f "\${SRC}" ]; then
  echo "curl shim: 404 Not Found for \${URL}" >&2
  exit 22
fi
if [ -n "\${OUT}" ]; then
  cp "\${SRC}" "\${OUT}"
else
  cat "\${SRC}"
fi
EOF
  chmod +x "${shim_dir}/curl"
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

# Build a restricted PATH containing essential utilities plus optional hashers
build_restricted_path() {
  bin_dir="$1"
  shift
  mkdir -p "${bin_dir}"
  for tool in uname tr mktemp rm tar gzip mkdir mv chmod cp basename cat awk grep printf sed cut sh; do
    tool_path=$(command -v "${tool}" 2>/dev/null || true)
    if [ -n "${tool_path}" ]; then
      ln -sf "${tool_path}" "${bin_dir}/${tool}"
    fi
  done
  for extra in "$@"; do
    extra_path=$(command -v "${extra}" 2>/dev/null || true)
    if [ -n "${extra_path}" ]; then
      ln -sf "${extra_path}" "${bin_dir}/${extra}"
    fi
  done
}

# --- Test 1: Mismatched checksum aborts without installing binary ---
RUN_DIR="${WORK_DIR}/mismatch"
build_fixture_archive "${RUN_DIR}"
create_curl_shim "${RUN_DIR}/shim" "${RUN_DIR}/releases" "${RUN_DIR}/requests.log"
printf "%s  %s\n" "0000000000000000000000000000000000000000000000000000000000000000" "${TARBALL}" > "${RUN_DIR}/releases/checksums.txt"

if INSTALL_DIR="${RUN_DIR}/install_bin" PATH="${RUN_DIR}/shim:${PATH}" sh "${INSTALL_SCRIPT}" "${TAG}" >"${RUN_DIR}/out.log" 2>&1; then
  fail "Test 1: install.sh succeeded despite mismatched checksum"
fi
grep -q "checksums.txt" "${RUN_DIR}/requests.log" || fail "Test 1: checksums.txt was not requested"
if [ -e "${RUN_DIR}/install_bin/${BINARY_EXE}" ]; then
  fail "Test 1: binary was installed despite mismatched checksum"
fi
echo "PASS: Test 1 (mismatched checksum rejected)"

# --- Test 2: Missing entry in checksums.txt aborts without installing binary ---
RUN_DIR="${WORK_DIR}/missing_entry"
build_fixture_archive "${RUN_DIR}"
create_curl_shim "${RUN_DIR}/shim" "${RUN_DIR}/releases" "${RUN_DIR}/requests.log"
printf "%s  %s\n" "1111111111111111111111111111111111111111111111111111111111111111" "okf_${VERSION}_other_arch.tar.gz" > "${RUN_DIR}/releases/checksums.txt"

if INSTALL_DIR="${RUN_DIR}/install_bin" PATH="${RUN_DIR}/shim:${PATH}" sh "${INSTALL_SCRIPT}" "${TAG}" >"${RUN_DIR}/out.log" 2>&1; then
  fail "Test 2: install.sh succeeded despite missing checksum entry"
fi
if [ -e "${RUN_DIR}/install_bin/${BINARY_EXE}" ]; then
  fail "Test 2: binary was installed despite missing checksum entry"
fi
echo "PASS: Test 2 (missing checksum entry rejected)"

# --- Test 3: Missing checksums.txt (404) aborts without installing binary ---
RUN_DIR="${WORK_DIR}/missing_file"
build_fixture_archive "${RUN_DIR}"
create_curl_shim "${RUN_DIR}/shim" "${RUN_DIR}/releases" "${RUN_DIR}/requests.log"

if INSTALL_DIR="${RUN_DIR}/install_bin" PATH="${RUN_DIR}/shim:${PATH}" sh "${INSTALL_SCRIPT}" "${TAG}" >"${RUN_DIR}/out.log" 2>&1; then
  fail "Test 3: install.sh succeeded despite missing checksums.txt"
fi
if [ -e "${RUN_DIR}/install_bin/${BINARY_EXE}" ]; then
  fail "Test 3: binary was installed despite missing checksums.txt"
fi
echo "PASS: Test 3 (missing checksums.txt rejected)"

# --- Test 4: Valid checksum installs binary ---
RUN_DIR="${WORK_DIR}/valid"
build_fixture_archive "${RUN_DIR}"
create_curl_shim "${RUN_DIR}/shim" "${RUN_DIR}/releases" "${RUN_DIR}/requests.log"
VALID_HASH=$(compute_sha256 "${RUN_DIR}/releases/${TARBALL}")
printf "%s  %s\n" "${VALID_HASH}" "${TARBALL}" > "${RUN_DIR}/releases/checksums.txt"

INSTALL_DIR="${RUN_DIR}/install_bin" PATH="${RUN_DIR}/shim:${PATH}" sh "${INSTALL_SCRIPT}" "${TAG}" >"${RUN_DIR}/out.log" 2>&1 \
  || fail "Test 4: install.sh failed with valid checksum: $(cat "${RUN_DIR}/out.log")"
grep -q "checksums.txt" "${RUN_DIR}/requests.log" || fail "Test 4: checksums.txt was not requested"
[ -x "${RUN_DIR}/install_bin/${BINARY_EXE}" ] || fail "Test 4: binary was not installed"
[ "$("${RUN_DIR}/install_bin/${BINARY_EXE}")" = "okf test binary" ] || fail "Test 4: installed binary output mismatch"
echo "PASS: Test 4 (valid checksum installed)"

# --- Test 5: No SHA-256 tool available fails closed ---
RUN_DIR="${WORK_DIR}/no_hasher"
build_fixture_archive "${RUN_DIR}"
create_curl_shim "${RUN_DIR}/shim" "${RUN_DIR}/releases" "${RUN_DIR}/requests.log"
ARCHIVE_HASH=$(compute_sha256 "${RUN_DIR}/releases/${TARBALL}")
printf "%s  %s\n" "${ARCHIVE_HASH}" "${TARBALL}" > "${RUN_DIR}/releases/checksums.txt"
build_restricted_path "${RUN_DIR}/restricted_bin"

if INSTALL_DIR="${RUN_DIR}/install_bin" PATH="${RUN_DIR}/shim:${RUN_DIR}/restricted_bin" sh "${INSTALL_SCRIPT}" "${TAG}" >"${RUN_DIR}/out.log" 2>&1; then
  fail "Test 5: install.sh succeeded with no SHA-256 tool available"
fi
grep -q "No SHA-256 verification tool found" "${RUN_DIR}/out.log" || fail "Test 5: expected clear error message, got: $(cat "${RUN_DIR}/out.log")"
if [ -e "${RUN_DIR}/install_bin/${BINARY_EXE}" ]; then
  fail "Test 5: binary was installed without SHA-256 tool"
fi
echo "PASS: Test 5 (no SHA-256 tool fails closed)"

# --- Test 6: Fallback hashers (shasum and openssl) ---
for hasher in shasum openssl; do
  if command -v "${hasher}" >/dev/null 2>&1; then
    RUN_DIR="${WORK_DIR}/hasher_${hasher}"
    build_fixture_archive "${RUN_DIR}"
    create_curl_shim "${RUN_DIR}/shim" "${RUN_DIR}/releases" "${RUN_DIR}/requests.log"
    ARCHIVE_HASH=$(compute_sha256 "${RUN_DIR}/releases/${TARBALL}")
    printf "%s  %s\n" "${ARCHIVE_HASH}" "${TARBALL}" > "${RUN_DIR}/releases/checksums.txt"
    build_restricted_path "${RUN_DIR}/restricted_bin" "${hasher}"

    INSTALL_DIR="${RUN_DIR}/install_bin" PATH="${RUN_DIR}/shim:${RUN_DIR}/restricted_bin" sh "${INSTALL_SCRIPT}" "${TAG}" >"${RUN_DIR}/out.log" 2>&1 \
      || fail "Test 6 (${hasher}): install.sh failed with valid checksum: $(cat "${RUN_DIR}/out.log")"
    [ -x "${RUN_DIR}/install_bin/${BINARY_EXE}" ] || fail "Test 6 (${hasher}): binary was not installed"
    echo "PASS: Test 6 (${hasher} fallback verified)"
  fi
done

echo "All install.sh offline verification tests passed."
