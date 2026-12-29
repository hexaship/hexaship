package risk

import "testing"

func TestFilesThatAreAlwaysYours(t *testing.T) {
	for _, f := range []string{
		".travis.yml", "azure-pipelines.yml", "bitbucket-pipelines.yml", ".drone.yml", "cloudbuild.yaml", ".goreleaser.yml", "action.yml",
		"tools/x/action.yaml", "vercel.json", "netlify.toml", "fly.toml", ".husky/pre-commit", "CODEOWNERS", "docs/CODEOWNERS", ".github/CODEOWNERS",
		"db/migrate/20260101_add.rb", "pyproject.toml", "setup.py", "build.gradle", "app/build.gradle.kts", "pom.xml", "build.rs", "GNUmakefile",
		"jest.config.js", "vite.config.ts", "playwright.config.ts", "conftest.py", "tox.ini", "schema.sql", "prisma/schema.prisma",
		"alembic/versions/a1.py", "Jenkinsfile", ".gitlab-ci.yml", ".circleci/config.yml",
	} {
		if len(Assess(Rules{}, []string{f}, nil)) == 0 {
			t.Errorf("%s is not kept for the person", f)
		}
	}
}

func TestFolderPatterns(t *testing.T) {
	for _, p := range []string{"src/wallet", "src/wallet/", "wallet", "wallet/", "/src/wallet", "src/wallet/**", "**/wallet"} {
		r, err := Parse([]byte(`{"person":["` + p + `"]}`))
		if err != nil {
			t.Fatal(p, err)
		}
		if len(Assess(r, []string{"src/wallet/pay/a.go"}, nil)) == 0 {
			t.Errorf("%q does not cover the folder", p)
		}
		if len(Assess(r, []string{"src/wallets.go"}, nil)) != 0 {
			t.Errorf("%q matches a neighbour", p)
		}
	}
	for _, p := range []string{"./src", "src//a", "../a", "a\\\\b", "[ab]", "!x", "/", " a"} {
		if _, err := Parse([]byte(`{"person":["` + p + `"]}`)); err == nil {
			t.Errorf("%q accepted", p)
		}
	}
}
