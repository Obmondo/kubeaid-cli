#!/bin/bash

set -uo pipefail

# Fails when a release binary contains a known vulnerable function that isn't in the allowlist.

REPO_ROOT="$(git rev-parse --show-toplevel)"
ALLOWLIST="${REPO_ROOT}/tools/govulncheck/allowlist.txt"

# Pinned rather than @latest : bump it together with the Go version.
GOVULNCHECK="golang.org/x/vuln/cmd/govulncheck@v1.10.0"

# The binaries .goreleaser-github.yaml releases, one build per OS. They're scanned built, not as
# source : a source scan loads every dependency at once and runs the CI runner out of memory.
TARGETS=(
  "kubeaid-cli linux/amd64"
  "kubeaid-cli darwin/arm64"
  "kubeaid-storagectl linux/amd64"
)

export LC_ALL=C
export CGO_ENABLED=0

WORK_DIR="$(mktemp -d)"
trap 'rm -rf "${WORK_DIR}"' EXIT
REPORT="${WORK_DIR}/report.json"

cd "${REPO_ROOT}" || exit 1

if ! GOBIN="${WORK_DIR}" go install "${GOVULNCHECK}"; then
  echo "installing govulncheck failed"
  exit 1
fi

for TARGET in "${TARGETS[@]}"; do
  read -r NAME PLATFORM <<< "${TARGET}"
  BINARY="${WORK_DIR}/${NAME}-${PLATFORM/\//-}"

  if ! GOOS="${PLATFORM%/*}" GOARCH="${PLATFORM#*/}" go build -o "${BINARY}" "./cmd/${NAME}"; then
    echo "building ${NAME} for ${PLATFORM} failed"
    exit 1
  fi

  if ! "${WORK_DIR}/govulncheck" -mode binary -format json "${BINARY}" >> "${REPORT}"; then
    echo "govulncheck failed on ${NAME} for ${PLATFORM}"
    exit 1
  fi
done

# A finding whose trace starts at a function names a vulnerable function linked into a binary.
# Package and module level findings only mean a vulnerable version is in the build.
CALLED="$(jq -r 'select(.finding.trace[0].function // "" | length > 0) | .finding.osv' "${REPORT}" | sort -u)"
ALLOWED="$(sed -e 's/#.*//' -e 's/[[:space:]]//g' "${ALLOWLIST}" | grep -v '^$' | sort -u)"

NEW="$(comm -23 <(printf '%s\n' "${CALLED}") <(printf '%s\n' "${ALLOWED}") | grep -v '^$')"
STALE="$(comm -13 <(printf '%s\n' "${CALLED}") <(printf '%s\n' "${ALLOWED}") | grep -v '^$')"

if [[ -n "${STALE}" ]]; then
  echo "No longer in a release binary, remove from tools/govulncheck/allowlist.txt:"
  while read -r ID; do
    echo "  ${ID}"
  done <<< "${STALE}"
fi

if [[ -n "${NEW}" ]]; then
  echo "The release binaries contain these known vulnerable functions:"
  while read -r ID; do
    echo "  ${ID}  https://pkg.go.dev/vuln/${ID}"
  done <<< "${NEW}"
  echo "Bump the affected module or Go version, or add the ID to tools/govulncheck/allowlist.txt with a reason."
  exit 1
fi

echo "govulncheck: the release binaries contain no known vulnerable function outside the allowlist"
