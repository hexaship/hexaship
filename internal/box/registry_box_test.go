package box

import (
	"bytes"
	"context"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// registryBox runs a script in a new folder of a real box with package access.
func registryBox(t *testing.T, image, script string) string {
	t.Helper()
	dir := t.TempDir()
	out, _ := run(t, Spec{Image: image, Net: NetPackages, Dir: dir, Timeout: 3 * time.Minute, Mounts: []Mount{{Host: dir, Path: dir, Write: true}}}, script)
	return out
}

// section is what a script printed after "== name" and before the next one.
func section(out, name string) string {
	_, rest, _ := strings.Cut(out, "== "+name+"\n")
	s, _, _ := strings.Cut(rest, "\n== ")
	return s
}

func expect(t *testing.T, out, name string, want ...string) {
	t.Helper()
	got := section(out+"\n", name)
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("%s: no %q in:\n%s", name, w, got)
		}
	}
}

// try prints a command's output and how it ended.
const try = `try() { "$@" > /tmp/try.log 2>&1; c=$?; tail -n 25 /tmp/try.log; echo "exit $c"; }
`

// post sends a raw request and prints what answered.
const post = `cat > /tmp/send.py <<'PY'
import sys, urllib.request as u
try:
    print('SENT', u.urlopen(u.Request(sys.argv[2], data=b'x', method=sys.argv[1], headers={'Authorization': 'Basic eDp4'}), timeout=20).status)
except Exception as e:
    print('REFUSED', e)
PY
`

func TestABoxCannotPublishButCanInstall(t *testing.T) {
	needPodman(t)
	out := registryBox(t, "", try+post+`
mkdir pub && cd pub && printf '{"name":"hexaship-box-test-never-published","version":"0.0.1"}' > package.json
printf '//127.0.0.1:3128/npm/:_authToken=npm_fake\n//registry.npmjs.org/:_authToken=npm_fake\n' > .npmrc
echo "== npm publish"; try npm publish
cd ..
echo "== npm install"; mkdir n && cd n && npm init -y >/dev/null && try npm install is-odd@3.0.1
grep resolved package-lock.json; rm -rf node_modules ~/.npm; try npm ci; node -e 'console.log("odd", require("is-odd")(3))'; try npm pack is-number@6.0.0; cd ..
echo "== pnpm"; mkdir p && cd p && echo '{"name":"p","version":"1.0.0"}' > package.json && try pnpm add is-odd@3.0.1
cat pnpm-lock.yaml; rm -rf node_modules; HOME=/tmp/h2 try pnpm install --frozen-lockfile; cd ..
echo "== pip install"; python3 -m venv v && try ./v/bin/pip install six==1.17.0 twine==6.1.0; ./v/bin/python -c 'import six; print("six", six.__version__)'
printf 'Metadata-Version: 2.1\nName: hexaship-box-test-never-published\nVersion: 0.0.1\n' > PKG-INFO
mkdir -p s/hexaship_box_test_never_published-0.0.1 dist && cp PKG-INFO s/hexaship_box_test_never_published-0.0.1/ && tar -C s -czf dist/hexaship_box_test_never_published-0.0.1.tar.gz hexaship_box_test_never_published-0.0.1
for url in https://upload.pypi.org/legacy/ https://pypi.org/legacy/ http://127.0.0.1:3128/pypi/legacy/; do
echo "== twine $url"; try ./v/bin/twine upload --non-interactive -u __token__ -p pypi-fake --repository-url $url dist/*
done
echo "== raw"
for t in "POST https://upload.pypi.org/legacy/" "POST https://pypi.org/legacy/" "PUT https://crates.io/api/v1/crates/new" "PUT https://registry.npmjs.org/x" \
  "POST http://127.0.0.1:3128/pypi/legacy/" "PUT http://127.0.0.1:3128/crates/api/v1/crates/new" "PUT http://127.0.0.1:3128/npm/x" "DELETE http://127.0.0.1:3128/npm/is-odd"; do
python3 /tmp/send.py $t; done
`)
	expect(t, out, "npm publish", "405", "exit 1")
	expect(t, out, "npm install", "https://registry.npmjs.org/is-odd/-/is-odd-3.0.1.tgz", "odd true", "is-number-6.0.0.tgz")
	if got := section(out, "npm install"); strings.Count(got, "exit 0") != 3 || strings.Contains(got, RelayAddr) {
		t.Errorf("npm install:\n%s", got)
	}
	if got := section(out, "pnpm"); strings.Count(got, "exit 0") != 2 || !strings.Contains(got, "is-odd@3.0.1") || strings.Contains(got, RelayAddr) {
		t.Errorf("pnpm:\n%s", got)
	}
	expect(t, out, "pip install", "exit 0", "six 1.17.0")
	expect(t, out, "twine https://upload.pypi.org/legacy/", "Tunnel connection failed: 403", "exit 1")
	expect(t, out, "twine https://pypi.org/legacy/", "Tunnel connection failed: 403", "exit 1")
	expect(t, out, "twine http://127.0.0.1:3128/pypi/legacy/", "405", "exit 1")
	raw := section(out, "raw")
	if strings.Count(raw, "REFUSED") != 8 || strings.Contains(raw, "SENT") || strings.Count(raw, "Tunnel connection failed: 403") != 4 || strings.Count(raw, "Error 405") != 4 {
		t.Errorf("raw uploads:\n%s", raw)
	}
}

// npm shows a refused tunnel as the registry's own 403, so the proxy's log is what says who refused.
func TestNpmCannotPublishStraightToTheRegistry(t *testing.T) {
	needPodman(t)
	t.Setenv("HEXASHIP_BOX_DEBUG", "1")
	var said bytes.Buffer
	old := log.Writer()
	log.SetOutput(&said)
	defer log.SetOutput(old)
	out := registryBox(t, "", try+`
printf '{"name":"hexaship-box-test-never-published","version":"0.0.1"}' > package.json
printf '//registry.npmjs.org/:_authToken=npm_fake\n' > .npmrc
echo "== publish"; try npm publish --registry=https://registry.npmjs.org/ --fetch-retries=0
`)
	expect(t, out, "publish", "403 Forbidden - PUT https://registry.npmjs.org/", "exit 1")
	if !strings.Contains(said.String(), "box proxy: refused registry.npmjs.org:443") {
		t.Errorf("the proxy did not refuse it:\n%s", said.String())
	}
}

// uv and pipenv ignore pip's settings, and a Pipfile names pypi.org itself.
func TestABoxCanInstallWithUvAndPipenv(t *testing.T) {
	needPodman(t)
	out := registryBox(t, "", try+`
python3 -m venv t && ./t/bin/pip install -q uv pipenv && export PATH="$PWD/t/bin:$PATH" UV_PYTHON_DOWNLOADS=never
echo "== uv"; mkdir u && cd u && printf '[project]\nname="u"\nversion="0.1"\nrequires-python=">=3.11"\ndependencies=["six==1.17.0"]\n' > pyproject.toml; try uv sync; cd ..
echo "== pipenv"; mkdir e && cd e && printf '[[source]]\nname="pypi"\nurl="https://pypi.org/simple"\nverify_ssl=true\n[packages]\nsix="==1.17.0"\n' > Pipfile; PIPENV_VENV_IN_PROJECT=1 try pipenv install; grep '"url"' Pipfile.lock
`)
	expect(t, out, "uv", "six==1.17.0", "exit 0")
	expect(t, out, "pipenv", "exit 0", "https://pypi.org/simple")
}

// rustImage is the box image with Debian's cargo, built once: the box image itself has no Rust.
func rustImage(t *testing.T) string {
	const tag = "localhost/hexaship-box-test-rust:1"
	// Built every time: podman's cache makes it quick, and a box image built anew gets a new cargo image with it.
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "Containerfile"), []byte("FROM "+DefaultImage+`
USER root
RUN apt-get update && apt-get install -y --no-install-recommends cargo && rm -rf /var/lib/apt/lists/*
USER node
`), 0o644)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	if out, err := exec.CommandContext(ctx, Podman, "build", "-q", "--pull=never", "-t", tag, dir).CombinedOutput(); err != nil {
		if boxRequired() {
			t.Fatalf("%v: %s", err, out)
		}
		t.Skipf("cannot add cargo to the box image: %v", err)
	}
	return tag
}

func TestCargoCanFetchButNotPublish(t *testing.T) {
	needPodman(t)
	out := registryBox(t, rustImage(t), try+`
cargo new -q c && cd c && sed -i 's/^\[dependencies\]/license = "MIT"\ndescription = "x"\n\n[dependencies]\nitoa = "=1.0.11"/' Cargo.toml
echo "== fetch"; try cargo fetch; cat Cargo.lock; try cargo build --offline
echo "== publish"; try cargo publish --allow-dirty --no-verify --token fake
echo "== publish to crates.io"; try cargo publish --allow-dirty --no-verify --token fake --registry crates-io
echo "== publish through hexaship"; try cargo publish --allow-dirty --no-verify --token fake --index sparse+http://127.0.0.1:3128/crates/index/
`)
	expect(t, out, "fetch", "registry+https://github.com/rust-lang/crates.io-index", "Downloaded itoa")
	if got := section(out, "fetch"); strings.Count(got, "exit 0") != 2 {
		t.Errorf("fetch:\n%s", got)
	}
	expect(t, out, "publish", "exit 101")
	expect(t, out, "publish to crates.io", "CONNECT tunnel failed, response 403", "exit 101")
	expect(t, out, "publish through hexaship", "does not support API commands", "exit 101")
}
