#!/bin/bash

set -uo pipefail

REPO_ROOT="$(git rev-parse --show-toplevel)"
DEST="${REPO_ROOT}/pkg/config/parser/k8s-eol.json"
URL="https://endoflife.date/api/kubernetes.json"

TMP="$(mktemp)"
INDENTED="$(mktemp)"

if curl -fsSL --max-time 15 "${URL}" -o "${TMP}"; then
    if jq '.' < "${TMP}" > "${INDENTED}"; then
        mv "${INDENTED}" "${DEST}"
        echo "fetch-k8s-eol: refreshed ${DEST}"
    else
        echo "fetch-k8s-eol: response is not valid JSON, keeping existing ${DEST}" >&2
    fi
else
    echo "fetch-k8s-eol: curl failed, keeping existing ${DEST}" >&2
fi

# The rancher/k3s image of each patch of every supported K8s minor version, the newest tag
# of each, built into the CLI so creating a Local cluster needs no lookup.
K3S_DEST="${REPO_ROOT}/pkg/config/parser/k3s-images.json"
K3S_TAGS_URL="${K3S_TAGS_URL:-https://hub.docker.com/v2/repositories/rancher/k3s/tags}"

# Prints the K3s release tags of minor version $1 (e.g. 1.36), leaving out rc
# and per-architecture tags. Docker Hub matches the name anywhere in a tag.
list_k3s_release_tags() {
    local page_url="${K3S_TAGS_URL}?page_size=100&name=v$1."
    local page i
    for ((i = 0; i < 10; i++)); do
        [ -n "${page_url}" ] || return 0
        page="$(curl -fsSL --max-time 15 "${page_url}")" || return 1
        jq -r --arg prefix "v$1." \
            '.results[].name | select(startswith($prefix) and test("^v[0-9]+\\.[0-9]+\\.[0-9]+-k3s[0-9]+$"))' \
            <<< "${page}" || return 1
        page_url="$(jq -r '.next // empty' <<< "${page}")" || return 1
    done
}

k3s_images=""
k3s_error=""
cycles="$(jq -r --arg today "$(date -u +%F)" \
    '.[] | select(.eol == false or .eol > $today) | .cycle' "${DEST}")" \
    || k3s_error="couldn't read the supported minor versions from ${DEST}"

if [ -z "${k3s_error}" ]; then
    while read -r cycle; do
        [ -n "${cycle}" ] || continue
        if ! tags="$(list_k3s_release_tags "${cycle}")"; then
            k3s_error="Docker Hub request failed"
            break
        fi
        # The newest tag of each patch, oldest patch first: K3s re-releases a patch as -k3s2, -k3s3,
        # and skips some, like v1.34.0. sort -V puts v1.36.10-k3s1 after v1.36.9-k3s2, and -k3s2
        # after -k3s1.
        patch_tags="$(sort -V <<< "${tags}" | awk -F'-k3s' 'NF == 2 { newest[$1] = $0; order[$1] = NR }
            END { for (patch in newest) print order[patch], newest[patch] }' | sort -n | cut -d' ' -f2)"
        if [ -z "${patch_tags}" ]; then
            echo "fetch-k8s-eol: no K3s image for ${cycle} yet" >&2
            continue
        fi
        while read -r tag; do
            k3s_images+="${cycle} ${tag}"$'\n'
        done <<< "${patch_tags}"
    done <<< "${cycles}"
fi

if [ -z "${k3s_error}" ] && [ -z "${k3s_images}" ]; then
    k3s_error="found no K3s image for any supported minor version"
fi

K3S_TMP="$(mktemp)"
if [ -n "${k3s_error}" ]; then
    echo "fetch-k8s-eol: ${k3s_error}, keeping existing ${K3S_DEST}" >&2
elif printf '%s' "${k3s_images}" |
    jq -Rn -S '[inputs | split(" ")] | group_by(.[0]) | map({(.[0][0]): map(.[1])}) | add' > "${K3S_TMP}"; then
    mv "${K3S_TMP}" "${K3S_DEST}"
    echo "fetch-k8s-eol: refreshed ${K3S_DEST}"
else
    echo "fetch-k8s-eol: jq failed, keeping existing ${K3S_DEST}" >&2
fi
rm -f "${K3S_TMP}"
