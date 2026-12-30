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
			from: [3]string{ci, ci, ci}, packages: "apps/api apps/web packages/renderer",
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
