#!/bin/sh
set -eu

repo_root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$repo_root"
workspace=$(mktemp -d)
trap 'rm -r -- "$workspace"' EXIT

go=${GO:-go}
requirement=$(./scripts/package-core.sh "${1:-HEAD}" "$workspace/proxy")
module=${requirement%@*}
consumer="$workspace/consumer"
cp -R QuickGameBusiness/examples/minimal "$consumer"

export GOWORK=off
export GOPROXY="file://$workspace/proxy,$("$go" env GOPROXY)"
export GONOPROXY=none
export GONOSUMDB="$module$("$go" env GONOSUMDB | sed '/^$/d; s/^/,/')"

"$go" -C "$consumer" mod edit -dropreplace="$module" -require="$requirement"
GOMODCACHE="$workspace/download" "$go" -C "$consumer" mod download -modcacherw "$requirement"
"$go" -C "$consumer" test -mod=mod -count=1 ./...
