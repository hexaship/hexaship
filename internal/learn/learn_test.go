package learn

import (
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/hexaship/hexaship/internal/core"
)

func files(m map[string]string) fstest.MapFS {
	out := fstest.MapFS{}
	for name, text := range m {
		out[name] = &fstest.MapFile{Data: []byte(text)}
	}
	return out
}

// monorepo is a pnpm and Turborepo repo with two apps and a package.
func monorepo(ci string, scripts string) fstest.MapFS {
	if scripts == "" {
		scripts = `{"build":"turbo run build","test":"turbo run test"}`
	}
	m := map[string]string{
		"package.json":                   `{"name":"acme","packageManager":"pnpm@9.1.0","scripts":` + scripts + `}`,
		"pnpm-lock.yaml":                 "lockfileVersion: '9.0'\n",
		"pnpm-workspace.yaml":            "packages:\n  - 'apps/*'\n  - \"packages/*\" # shared\n  - '!apps/old'\nonlyBuiltDependencies:\n  - esbuild\n",
		"turbo.json":                     "{\n  // tasks\n  \"tasks\": {\"build\": {}, \"test\": {}, \"lint\": {}}\n}",
		"apps/web/package.json":          `{"name":"@acme/web","scripts":{"build":"next build","test":"vitest run"}}`,
		"apps/api/package.json":          `{"name":"@acme/api","scripts":{"build":"tsc -b","test":"vitest run"}}`,
		"apps/old/package.json":          `{"name":"@acme/old"}`,
		"packages/renderer/package.json": `{"name":"@acme/renderer","scripts":{"build":"tsc -b"}}`,
	}
	if ci != "" {
		m[".github/workflows/ci.yml"] = ci
	}
	return files(m)
}

func steps(run ...string) string {
	out := "name: ci\non:\n  pull_request:\n  push:\n    branches: [main]\njobs:\n  check:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: actions/checkout@v4\n"
	for _, r := range run {
		out += "      - run: " + r + "\n"
	}
	return out
}

func TestRead(t *testing.T) {
	const ci, lock = ".github/workflows/ci.yml", "pnpm-lock.yaml"
	install := "pnpm install --frozen-lockfile"
	for name, c := range map[string]struct {
		repo                 fstest.MapFS
		install, build, test string
		from                 [3]string
		packages             string
	}{
		// The failure this is for: CI builds one app, so a change to the API was never built.
		"a monorepo whose CI builds one app": {
			repo:    monorepo(steps(install, "pnpm turbo run build --filter=@acme/web", "pnpm test"), ""),
			install: install, build: "pnpm turbo run build", test: "pnpm test",
			from: [3]string{ci, ci, ci}, packages: "apps/api apps/web packages/renderer",
		},
		"the top script builds one app": {
			repo:    monorepo(steps(install, "pnpm build", "pnpm test"), `{"build":"turbo run build --filter=@acme/web","test":"pnpm --filter @acme/web test"}`),
			install: install, build: "pnpm exec turbo run build", test: "pnpm exec turbo run test",
			from: [3]string{ci, ci, ci}, packages: "apps/api apps/web packages/renderer",
		},
		"CI reaches every package one by one": {
			repo: monorepo(steps(install, "pnpm --filter @acme/web build", "pnpm --filter=@acme/api build",
				"pnpm -F './packages/*' build", "cd apps/web && pnpm test", "pnpm --dir apps/api test"), ""),
			install: install,
			build:   "pnpm --filter @acme/web build && pnpm --filter=@acme/api build && pnpm -F './packages/*' build",
			test:    "(cd apps/web && pnpm test) && pnpm --dir apps/api test",
			from:    [3]string{ci, ci, ci}, packages: "apps/api apps/web packages/renderer",
		},
		"a script for one thing at the top stands for no package": {
			repo:    monorepo(steps("pnpm install", "pnpm build:tokens", "pnpm --filter @acme/web build", "pnpm test"), ""),
			install: "pnpm install", build: "pnpm build:tokens && pnpm exec turbo run build", test: "pnpm test",
			from: [3]string{ci, ci, ci}, packages: "apps/api apps/web packages/renderer",
		},
		"nx": {
			repo:    monorepo(steps("pnpm install", "npx nx affected -t build test"), ""),
			install: "pnpm install", build: "pnpm exec nx run-many -t build", test: "pnpm exec nx run-many -t test",
			from: [3]string{ci, ci + affectedNote, ci + affectedNote}, packages: "apps/api apps/web packages/renderer",
		},
		"a matrix over the apps": {
			repo:    monorepo(steps("pnpm install", "pnpm turbo run lint build test --filter=${{ matrix.app }}"), ""),
			install: "pnpm install", build: "pnpm turbo run build", test: "pnpm turbo run test",
			from: [3]string{ci, ci, ci}, packages: "apps/api apps/web packages/renderer",
		},
		"a monorepo with no CI": {
			repo: monorepo("", `{"build":"pnpm --filter @acme/web build"}`),
			// no top test script: turbo.json's task runs them all
			install: install, build: "pnpm exec turbo run build", test: "pnpm exec turbo run test",
			from: [3]string{lock, "turbo.json", "turbo.json"}, packages: "apps/api apps/web packages/renderer",
		},
		"one npm package with no CI": {
			repo: files(map[string]string{"package.json": `{"scripts":{"build":"vite build","test":"vitest run"}}`,
				"package-lock.json": "{}"}),
			install: "npm ci", build: "npm run build", test: "npm test",
			from: [3]string{"package-lock.json", "package.json", "package.json"},
		},
		"the test script npm init writes, and a Makefile": {
			repo: files(map[string]string{"package.json": `{"scripts":{"test":"echo \"Error: no test specified\" && exit 1"}}`,
				"Makefile": "test:\n\t./run-tests\n"}),
			test: "make test", from: [3]string{"", "", "Makefile"},
		},
		"Go": {
			repo: files(map[string]string{"go.mod": "module example/app\n", ".github/workflows/ci.yml": `on: [pull_request]
jobs:
  test:
    steps:
      - name: Format
        run: test -z "$(gofmt -l .)"
      - name: Test
        run: |
          go vet ./...
          go test ./... 2>&1 | tee test.log
`}),
			test: "go test ./...", from: [3]string{"", "", ci + `, step "Test"`},
		},
		"a folder of its own": {
			repo: files(map[string]string{".github/workflows/ci.yml": `on: pull_request
defaults:
  run:
    working-directory: ./web
jobs:
  test:
    steps:
      - run: npm ci
      - run: |
          npm run build
          cd ../server
          go test \
            ./...
      - working-directory: tools
        run: make test
`}),
			install: "cd web && npm ci", build: "cd web && npm run build",
			test: "(cd server && go test ./...) && (cd tools && make test)",
			from: [3]string{ci, ci, ci},
		},
		"comments, a runner's own values and a job that also tests": {
			repo: files(map[string]string{".github/workflows/test-and-deploy.yml": `on: pull_request
jobs:
  test-then-release:
    steps:
      - run: make build # everything
      - run: make test > "$GITHUB_STEP_SUMMARY"
      - run: cargo test --target ${{ matrix.target }}
      - run: go test -coverprofile=$RUNNER_TEMP/c ./...
`}),
			build: "make build", test: "make test",
			from: [3]string{"", ".github/workflows/test-and-deploy.yml", ".github/workflows/test-and-deploy.yml"},
		},
		"deploy and release steps are left out": {
			repo: files(map[string]string{
				".github/workflows/ci.yml": `on: pull_request
jobs:
  test:
    steps:
      - run: pip install ruff
      - run: pip install -r requirements.txt
      - run: ruff check .
      - run: pytest -q
      - run: docker build -t acme/app .
      - run: echo "${{ secrets.TOKEN }}" | docker push acme/app
      - run: npm run test:e2e
  deploy-production:
    steps:
      - run: make build
      - run: ./deploy.sh
`,
				".github/workflows/release.yml": "on: [push, pull_request]\njobs:\n  x:\n    steps:\n      - run: go build ./cmd/app\n",
			}),
			install: "pip install -r requirements.txt", test: "pytest -q", from: [3]string{ci, "", ci},
		},
		"pull requests come before pushes": {
			repo: files(map[string]string{
				".github/workflows/a.yml": "on:\n  push:\njobs:\n  x:\n    steps:\n      - run: make build\n      - run: make check\n",
				".github/workflows/b.yml": "on: pull_request\njobs:\n  x:\n    steps:\n      - run: make test\n",
			}),
			build: "make build", test: "make test", from: [3]string{"", ".github/workflows/a.yml", ".github/workflows/b.yml"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			l := Read(c.repo, "main")
			for i, got := range [][]Command{l.Install, l.Build, l.Test} {
				want := []string{c.install, c.build, c.test}[i]
				if Join(got) != want {
					t.Errorf("%s: %q, want %q", []string{"install", "build", "test"}[i], Join(got), want)
				} else if want != "" && got[0].From != c.from[i] {
					t.Errorf("%s from %q, want %q", want, got[0].From, c.from[i])
				}
			}
			var dirs []string
			for _, p := range l.Packages {
				dirs = append(dirs, p.Dir)
			}
			slices.Sort(dirs)
			if got := strings.Join(dirs, " "); got != c.packages {
				t.Errorf("packages %q, want %q", got, c.packages)
			}
		})
	}
}

func TestMissed(t *testing.T) {
	l := Read(monorepo("", ""), "main")
	for line, want := range map[string]string{
		"turbo run build --filter=@acme/web":                      "apps/api packages/renderer",
		"pnpm install && pnpm --filter web build":                 "apps/api packages/renderer",
		"cd apps/web && pnpm build && cp -r dist {out}/":          "apps/api packages/renderer",
		"pnpm --filter @acme/web... build":                        "apps/api packages/renderer",
		"turbo run build --filter={apps/*}[origin/main]":          "apps/api apps/web packages/renderer",
		"pnpm --filter './apps/*' build":                          "packages/renderer",
		"pnpm turbo run build":                                    "",
		"pnpm build && pnpm --filter web deploy {out}/web":        "",
		"pnpm -r --if-present run build":                          "",
		"pnpm --filter '!@acme/docs' build":                       "",
		"make build":                                              "",
		"pnpm --filter web --filter api --filter renderer build":  "",
		"(cd apps/web && next build) && (cd apps/api && tsc -b)":  "packages/renderer",
		"turbo run build --filter=web && turbo run build":         "",
		"turbo run build --filter=web || true && turbo run build": "",
	} {
		var got []string
		for _, p := range l.Missed(Build, line) {
			got = append(got, p.Dir)
		}
		slices.Sort(got)
		if g := strings.Join(got, " "); g != want {
			t.Errorf("%q leaves out %q, want %q", line, g, want)
		}
	}
	// packages/renderer has no tests, so none are needed from it.
	if got := l.Missed(Test, "pnpm --filter web --filter api test"); got != nil {
		t.Errorf("%v", got)
	}
}

func TestHas(t *testing.T) {
	c := Command{Text: "go test ./..."}
	for line, want := range map[string]bool{
		"go test ./...":                         true,
		"make gen &&  go  test ./... && echo k": true,
		"(cd web && npm ci) && go test ./...":   true,
		"go test ./... -run One":                false,
		"go test ./... || true":                 false,
		"go test ./... | cat":                   false,
		"cd web && go test ./...":               false,
		"echo go test ./...":                    false,
		`echo "x && go test ./..."`:             false,
	} {
		if got := Has(line, c); got != want {
			t.Errorf("%q: %v", line, got)
		}
	}
}

func TestSourcesAndData(t *testing.T) {
	l := Read(monorepo(steps("pnpm install --frozen-lockfile", "pnpm test"), ""), "main")
	got := l.Sources(core.Profile{Build: "pnpm install --frozen-lockfile && pnpm run build", Test: "pnpm test"})
	if got[Install] != ".github/workflows/ci.yml" || got[Test] != ".github/workflows/ci.yml" || got[Build] != "package.json" {
		t.Errorf("%v", got)
	}
	if got = l.Sources(core.Profile{Test: "pnpm vitest"}); got[Test] != FromAgent || got[Build] != "" || got[Install] != "" {
		t.Errorf("%v", got)
	}
	if d := l.Data(); !strings.Contains(d, `"run": "pnpm test"`) || !strings.Contains(d, `"from_ci": true`) || !strings.Contains(d, "apps/api") {
		t.Error(d)
	}
	if d := Read(files(map[string]string{"README.md": "x"}), "").Data(); d != "" {
		t.Error(d)
	}
}

// What CI runs only for changed packages is run for the whole repo: a box has no git history.
func TestAffectedOnlyIsWidened(t *testing.T) {
	const reason = " (affected-only in CI; the box has no git history, so every package is built and tested)"
	const install = "pnpm install --frozen-lockfile"
	for ci, want := range map[string]string{
		"pnpm turbo run build --filter=...[origin/main]":                          "pnpm turbo run build",
		"pnpm turbo run build --filter=[HEAD^1]":                                  "pnpm turbo run build",
		`pnpm turbo run build --filter "...[origin/${{ github.base_ref }}]"`:      "pnpm turbo run build",
		"pnpm turbo run build --affected":                                         "pnpm turbo run build",
		"TURBO_SCM_BASE=${{ github.sha }} pnpm turbo run build --affected":        "pnpm turbo run build",
		`pnpm --filter "...[origin/main]" build`:                                  "pnpm exec turbo run build",
		"pnpm --filter=...^[origin/main]... run build":                            "pnpm exec turbo run build",
		"npx nx affected -t build --base=origin/main --head=HEAD":                 "pnpm exec nx run-many -t build",
		"pnpm nx affected:build --base=origin/${{ github.base_ref }}":             "pnpm exec nx run-many -t build",
		"pnpm turbo run build --affected --filter=@acme/web":                      "pnpm turbo run build",
		"pnpm turbo run build --filter=...[origin/main] --filter=./packages/*":    "pnpm turbo run build",
		"pnpm --filter @acme/web... --filter=...[origin/main] run build --silent": "pnpm exec turbo run build",
	} {
		l := Read(monorepo(steps(install, ci), ""), "main")
		if Join(l.Build) != want {
			t.Errorf("%s: %q, want %q", ci, Join(l.Build), want)
			continue
		}
		if from := l.Build[0].From; from != ".github/workflows/ci.yml"+reason {
			t.Errorf("%s: from %q", ci, from)
		}
	}
	// Through the top script, and in a repo of one package.
	l := Read(monorepo(steps(install, "pnpm build", "pnpm test"),
		`{"build":"turbo run build --affected","test":"turbo run lint test --filter=...[origin/main]"}`), "main")
	if Join(l.Build) != "pnpm exec turbo run build" || Join(l.Test) != "pnpm exec turbo run test" || !strings.HasSuffix(l.Test[0].From, reason) {
		t.Errorf("%+v %+v", l.Build, l.Test)
	}
	l = Read(monorepo("", `{"test":"turbo run test --affected"}`), "main")
	if Join(l.Test) != "pnpm exec turbo run test" || l.Test[0].From != "package.json"+reason {
		t.Errorf("%+v", l.Test)
	}
	l = Read(files(map[string]string{"package.json": "{}", ".github/workflows/ci.yml": steps("npx nx affected -t test", "pnpm --filter=[HEAD^1] build")}), "main")
	if Join(l.Test) != "npx nx run-many -t test" || Join(l.Build) != "pnpm build" || !strings.HasSuffix(l.Build[0].From, reason) {
		t.Errorf("%+v %+v", l.Build, l.Test)
	}
}

func TestWholeRepo(t *testing.T) {
	l := Read(monorepo("", ""), "main")
	for line, want := range map[string]string{
		"pnpm i && turbo run build --filter=...[origin/main] && cp -r x {out}": "pnpm i && turbo run build && cp -r x {out}",
		"pnpm test -- --filter=[slow]":                                         "pnpm test -- --filter=[slow]",
		"turbo run test --affected -- --affected":                              "turbo run test -- --affected",
		`pnpm -w --filter="...[origin/main]" test`:                             "pnpm -w test",
		"pnpm --workspace-root --filter=[HEAD^1] build":                        "pnpm --workspace-root build",
		`turbo  run test --affected  --log-order "a  b"`:                       `turbo run test --log-order "a  b"`,
		`grep -F "[error]" log && tool --affected`:                             `grep -F "[error]" log && tool --affected`,
		"turbo run test --filter [HEAD^1]":                                     "turbo run test",
		"(cd a && turbo run build --affected)":                                 "(cd a && turbo run build)",
		"nx affected -t build --base main; vite build --base=/app/":            "nx run-many -t build; vite build --base=/app/",
		`pnpm --filter="...[origin/main]" test`:                                "pnpm -r test",
		"turbo run build --filter=web...[origin/main]":                         "turbo run build --filter=web...[origin/main]",
		"turbo run build --filter={apps/*}[origin/main]":                       "turbo run build --filter={apps/*}[origin/main]",
	} {
		if got := l.WholeRepo(line); got != want {
			t.Errorf("%q: %q, want %q", line, got, want)
		}
	}
}

func TestWorkingDirectoryIsNeverShell(t *testing.T) {
	for dir, want := range map[string]string{
		"web":             "cd web && make test",
		"./my app":        "cd 'my app' && make test",
		"web; rm -rf x":   "",
		"$(id)":           "",
		"a`id`":           "",
		"it's":            "",
		"../outside":      "",
		"web/../api":      "",
		"/etc":            "",
		"-x":              "",
		"${{ matrix.d }}": "",
	} {
		ci := "on: pull_request\njobs:\n  x:\n    steps:\n      - run: make test\n        working-directory: " + dir + "\n"
		l := Read(files(map[string]string{".github/workflows/ci.yml": ci}), "main")
		if got := Join(l.Test); got != want {
			t.Errorf("%q: %q, want %q", dir, got, want)
		} else if want != "" && !Has(got, l.Test[0]) {
			t.Errorf("%q does not have its own command", got)
		}
	}
}

func TestPushOfATagIsNotACheck(t *testing.T) {
	for on, want := range map[string]string{
		"on:\n  push:\n    tags:\n      - 'v*'\n":                "",
		"on:\n  push:\n    tags: [v*]\n  workflow_dispatch:\n":   "",
		"on:\n  push: {tags: ['v*']}\n":                          "",
		"on:\n  push:\n    branches: [main]\n    tags: ['v*']\n": "make build",
		"on:\n  push:\n    branches: [main]\n":                   "make build",
		"on: push\n":                                             "make build",
		"on:\n  pull_request:\n  push:\n    tags: ['v*']\n":      "make build",
	} {
		ci := on + "jobs:\n  x:\n    steps:\n      - run: make build\n"
		if got := Join(Read(files(map[string]string{".github/workflows/build.yml": ci}), "main").Build); got != want {
			t.Errorf("%q: %q, want %q", on, got, want)
		}
	}
}

func TestACompilerByHandIsNotTheWholeRepo(t *testing.T) {
	l := Read(monorepo("", ""), "main")
	for line, missed := range map[string]bool{
		"npx next build":                  true,
		"pnpm install && next build":      true,
		"pnpm exec tsc -b":                true,
		"npx next build && pnpm -r build": false,
	} {
		if got := l.Missed(Build, line); (len(got) > 0) != missed {
			t.Errorf("%q leaves out %v", line, got)
		}
	}
	// What CI or the top script itself runs is the repo's own way.
	for _, repo := range []fstest.MapFS{monorepo(steps("pnpm install", "npx next build"), ""), monorepo("", `{"build":"next build"}`)} {
		if got := Read(repo, "main").Missed(Build, "npx next build"); got != nil {
			t.Errorf("%v", got)
		}
	}
}

func TestAFilterAfterDashesStays(t *testing.T) {
	l := Read(monorepo(steps("pnpm install", "pnpm turbo run build --filter=@acme/web -- --filter=x"), ""), "main")
	if got := Join(l.Build); got != "pnpm turbo run build -- --filter=x" {
		t.Error(got)
	}
}

func TestNoTest(t *testing.T) {
	for line, none := range map[string]bool{
		"":                                    true,
		"npm ci && npm run build":             true,
		"(cd web && pnpm install)":            true,
		"pnpm turbo run build test":           false,
		"make build test":                     false,
		"make build check":                    false,
		"pnpm turbo run build check":          false,
		"pnpm turbo run build test-unit":      false,
		"turbo run build lint typecheck":      false,
		"nx run-many -t build unit":           false,
		"pnpm turbo run build test:e2e":       false,
		"CI=true npm run build":               true,
		"npm run build:test":                  true,
		"npm run build -- --test":             true,
		"make -j 4 build":                     false,
		"make build V=1":                      true,
		"turbo run build --concurrency 4":     true,
		"nx run-many -t build --parallel 3":   true,
		"npm ci && ./run-tests.sh":            false,
		"go build ./... && go test ./...":     false,
		"./gradlew build":                     false,
		"mvn package":                         false,
		"pnpm build && node --test test/*.js": false,
	} {
		if NoTest(line) != none {
			t.Errorf("%q: %v", line, !none)
		}
	}
	// A line made only of what the repo's files say is not the agent's.
	l := Read(monorepo(steps("pnpm install", "pnpm turbo run build"), ""), "main")
	if got := l.Sources(core.Profile{Test: "pnpm install && pnpm turbo run build"}); got[Test] == FromAgent {
		t.Error(got)
	}
}
