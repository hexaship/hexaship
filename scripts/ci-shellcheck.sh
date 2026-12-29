#!/usr/bin/env bash
# CI: shellcheck on the scripts people run. The runner image has no shellcheck, so a pinned release is fetched and its
# checksum checked. No sudo. Linux x86_64 only.
set -euo pipefail
cd "$(dirname "$0")/.."

version=v0.12.0
sum=28827970d4166f58329182a0593f506ea54b40e34f18414ff43392baff9dc754
name=shellcheck-$version.linux.x86_64.tar.xz
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT

curl -fsSL --retry 3 -o "$dir/$name" "https://github.com/koalaman/shellcheck/releases/download/$version/$name"
echo "$sum  $dir/$name" | sha256sum -c --quiet -
tar -C "$dir" -xJf "$dir/$name"
# Among the plugins' files only the shell scripts: named .sh, or with a shell's #! line.
files=(install.sh scripts/*.sh)
shebang='^#!.*[/ ](ba|da)?sh( |$)'
while IFS= read -r -d '' f; do
	first=
	read -r first <"$f" || true
	if [[ $f == *.sh || $first =~ $shebang ]]; then files+=("$f"); fi
done < <(find plugins -type f -print0)
# The boxes and release slots' scripts, the fork guard and the pull request slots' job script (ci/runner). The other pull request
# slot scripts are not checked yet.
files+=(ci/runner/fork-guard*.sh ci/runner/job-image_test.sh ci/runner/host/hexaship-ci-job ci/runner/boxes/*.sh ci/runner/release/*.sh ci/runner/host/install-boxes.sh ci/runner/host/hexaship-ci-boxes-job ci/runner/host/install-release.sh ci/runner/host/hexaship-ci-release-job ci/runner/host/hexaship-ci-mint)
"$dir/shellcheck-$version/shellcheck" "${files[@]}"
printf 'shellcheck %s: clean\n' "$version"
printf '  %s\n' "${files[@]}"
