#!/bin/sh
set -eu

if [ "$#" -ne 2 ]; then
    printf '用法: %s <Git 提交> <Go 模块代理目录>\n' "$0" >&2
    exit 2
fi

revision=$(git rev-parse --verify --end-of-options "$1^{commit}")
export TZ=UTC
version_date=$(git show -s --format=%cd --date=format-local:%Y%m%d%H%M%S "$revision")
commit_time=$(git show -s --format=%cd --date=format-local:%Y-%m-%dT%H:%M:%SZ "$revision")
version="v0.0.0-$version_date-$(printf '%.12s' "$revision")"
module=$(git show "$revision:QuickGameCore/go.mod" | awk '$1 == "module" {print $2; exit}')
if [ -z "$module" ]; then
    printf '%s\n' '未找到 Core 的 Go module 路径' >&2
    exit 1
fi
# Go 模块代理以 ! 加小写字母编码模块路径中的大写字母。
escaped_module=$(printf '%s' "$module" | LC_ALL=C sed 's/[A-Z]/!&/g' | LC_ALL=C tr 'A-Z' 'a-z')
destination="$2/$escaped_module/@v"

mkdir -p "$destination"
staging=$(mktemp -d "$destination/.package-core.XXXXXX")
trap 'rm -rf "$staging"' EXIT

git show "$revision:QuickGameCore/go.mod" > "$staging/$version.mod"
git archive --format=zip --prefix="$module@$version/" \
    -o "$staging/$version.zip" "$revision:QuickGameCore"
# Go 解包时跳过目录条目，去掉这些条目可让 ZIP 与解包目录的校验值一致。
zip -dq "$staging/$version.zip" '*/'
printf '{"Version":"%s","Time":"%s"}\n' "$version" "$commit_time" > "$staging/$version.info"

for extension in mod zip info; do
    mv -f "$staging/$version.$extension" "$destination/"
done
printf '%s@%s\n' "$module" "$version"
