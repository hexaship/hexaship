#!/usr/bin/env bash
# Builds a release: scripts/release.sh <version> [folder]   (version like 0.1.0 or v0.1.0; folder default dist, and a relative folder is taken from the repo root)
# In the folder: hexaship_<version>_<os>_<arch>.tar.gz for linux amd64 and arm64 and darwin arm64, SHA256SUMS, and NOTES.md
# (that version's section of CHANGELOG.md). It publishes nothing. The same commit and Go give the same bytes, from a clean
# checkout only: it stops if git sees any change, because Go would stamp the program "modified" (the folder must be outside the
# repo or ignored, like dist). Needs Go and GNU tar (Linux). HEXASHIP_RELEASE_TARGETS (like linux/amd64) limits the targets, for tests.
set -euo pipefail
export LC_ALL=C   # fixed file order (licence files, sort), so every machine builds the same bytes

root=$(cd "$(dirname "$0")/.." && pwd)
die() {
	printf '%s\n' "$*" >&2
	exit 1
}

[ $# = 1 ] || [ $# = 2 ] || die "Use: scripts/release.sh <version> [folder]"
version=${1#v}
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] || die "Not a version: $1"
cd "$root"
# A program built in a tree with changes says "modified" and its bytes differ. Checked again before each build, since the
# output folder may be inside the tree.
clean() { [ -z "$(git status --porcelain)" ] || die "The tree has changes (git status). A release is built from a clean checkout only."; }
clean
mkdir -p "${2:-dist}"
out=$(cd "${2:-dist}" && pwd)

notes=$(awk -v v="$version" '$1 == "##" {on = ($2 == v); next} on' CHANGELOG.md)
[ -n "$notes" ] || die "CHANGELOG.md has no section \"## $version\"."
printf '%s\n' "$notes" >"$out/NOTES.md"

epoch=$(git log -1 --format=%ct)
stage=$(mktemp -d)
trap 'rm -rf "${stage:?}"' EXIT
cp LICENSE NOTICE "$stage/"
names=()
for target in ${HEXASHIP_RELEASE_TARGETS:-linux/amd64 linux/arm64 darwin/arm64}; do
	os=${target%/*} arch=${target#*/}
	name=hexaship_${version}_${os}_${arch}.tar.gz
	echo "Building $name"
	clean
	# No cgo (the SQLite here is pure Go), no paths of this computer, and the oldest chip level of each kind.
	CGO_ENABLED=0 GOOS=$os GOARCH=$arch GOAMD64=v1 GOARM64=v8.0 go build -trimpath \
		-ldflags "-s -w -buildid= -X github.com/hexaship/hexaship/internal/cli.Version=$version" \
		-o "$stage/hexaship" ./cmd/hexaship
	# The licence texts of every module linked into this program (MIT and BSD ask for them with binary copies).
	: >"$stage/THIRD_PARTY_NOTICES"
	CGO_ENABLED=0 GOOS=$os GOARCH=$arch go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' ./cmd/hexaship |
		LC_ALL=C sort -u | while read -r mpath mver mdir; do
		found=0
		for lf in "$mdir"/LICENSE* "$mdir"/COPYING* "$mdir"/NOTICE*; do
			[ -f "$lf" ] || continue
			found=1
			{
				printf '==== %s %s: %s ====\n\n' "$mpath" "$mver" "${lf##*/}"
				cat "$lf"
				printf '\n'
			} >>"$stage/THIRD_PARTY_NOTICES"
		done
		[ "$found" = 1 ] || die "No licence file in $mdir ($mpath $mver)"
	done
	tar -C "$stage" --sort=name --owner=0 --group=0 --numeric-owner --mtime="@$epoch" --mode=u+rwX,go=rX \
		-cf - LICENSE NOTICE THIRD_PARTY_NOTICES hexaship | gzip -n -9 >"$out/$name"
	names+=("$name")
done
(cd "$out" && sha256sum "${names[@]}" >SHA256SUMS)
cat "$out/SHA256SUMS"
