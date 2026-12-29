#!/usr/bin/env bash
# scripts/release.sh on a clean clone of HEAD (commit what you test first): two builds give the same SHA256SUMS, the program says
# no "modified", and a tree with changes is refused. One target (linux/amd64) keeps it quick. Needs Go and GNU tar.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "${tmp:?}"' EXIT
export HEXASHIP_RELEASE_TARGETS=linux/amd64
failed=0
ok() { echo "ok    $1"; }
bad() {
	echo "FAIL  $1"
	failed=1
}

git clone -q "$root" "$tmp/repo"
cd "$tmp/repo"
version=$(awk '$1 == "##" && $2 ~ /^[0-9]/ {print $2; exit}' CHANGELOG.md)

bash scripts/release.sh "$version" >"$tmp/one.log" 2>&1 || { cat "$tmp/one.log"; bad "the default folder (dist) builds"; exit 1; }
ok "the default folder (dist) builds"
if [ -z "$(git status --porcelain)" ]; then ok "dist leaves the tree clean"; else bad "dist is not ignored"; fi
bash scripts/release.sh "$version" "$tmp/out2" >"$tmp/two.log" 2>&1 || { cat "$tmp/two.log"; bad "a folder outside the tree builds"; exit 1; }
if cmp -s dist/SHA256SUMS "$tmp/out2/SHA256SUMS"; then ok "two builds give the same SHA256SUMS"; else bad "SHA256SUMS differ: $(cat dist/SHA256SUMS "$tmp/out2/SHA256SUMS")"; fi

if [ "$(go env GOARCH)" = amd64 ] && [ "$(go env GOOS)" = linux ]; then
	mkdir "$tmp/run"
	tar -C "$tmp/run" -xzf "dist/hexaship_${version}_linux_amd64.tar.gz" hexaship
	got=$("$tmp/run/hexaship" version)
	if [[ $got == "hexaship $version"* ]]; then ok "the program says its version"; else bad "version output: $got"; fi
	if [[ $got != *modified* ]]; then ok "the program does not say modified"; else bad "version output says modified: $got"; fi
else
	echo "skip  running the program: this is not linux/amd64"
fi

echo change >>README.md
if bash scripts/release.sh "$version" "$tmp/out3" >"$tmp/three.log" 2>&1; then bad "a tree with changes was built"; else
	if grep -q "clean checkout only" "$tmp/three.log"; then ok "a tree with changes is refused"; else bad "refused without saying why: $(cat "$tmp/three.log")"; fi
fi
git checkout -q README.md
mkdir -p inside # an untracked, not ignored folder in the tree
if bash scripts/release.sh "$version" inside >"$tmp/four.log" 2>&1; then bad "an output folder that dirties the tree was accepted"; else
	if grep -q "clean checkout only" "$tmp/four.log"; then ok "an output folder that dirties the tree is refused"; else bad "refused without saying why: $(cat "$tmp/four.log")"; fi
fi
exit "$failed"
