package github

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const secretToken = "ghs_SECRETTOKEN1234567890"

type fakeAPI struct {
	key     *rsa.PrivateKey
	mints   atomic.Int32
	failMsg string
	owner   string // who GET /app says the App belongs to
	t       *testing.T
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	auth := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	switch {
	case r.URL.Path == "/repos/o/n/installation":
		f.checkJWT(auth)
		w.Write([]byte(`{"id":5,"app_slug":"hexa"}`))
	case r.URL.Path == "/repos/o/missing/installation":
		w.WriteHeader(404)
		w.Write([]byte(`{"message":"Not Found"}`))
	case r.URL.Path == "/repos/acme/n/installation":
		w.WriteHeader(404)
	case r.URL.Path == "/app" && f.owner != "":
		f.checkJWT(auth)
		json.NewEncoder(w).Encode(map[string]any{"owner": map[string]string{"login": f.owner}})
	case r.URL.Path == "/app/installations/5/access_tokens":
		f.checkJWT(auth)
		if f.failMsg != "" {
			w.WriteHeader(422)
			json.NewEncoder(w).Encode(map[string]string{"message": f.failMsg})
			return
		}
		var in struct {
			Repositories []string
			Permissions  map[string]string
		}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &in)
		if len(in.Repositories) != 1 || in.Repositories[0] != "n" || len(in.Permissions) != 2 ||
			in.Permissions["contents"] != "write" || in.Permissions["pull_requests"] != "write" {
			f.t.Errorf("bad mint body %s", b)
		}
		f.mints.Add(1)
		json.NewEncoder(w).Encode(map[string]any{"token": secretToken, "expires_at": now().Add(time.Hour).UTC().Format(time.RFC3339)})
	default:
		w.WriteHeader(404)
	}
}

func (f *fakeAPI) checkJWT(tok string) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		f.t.Errorf("not a jwt")
		return
	}
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(&f.key.PublicKey, crypto.SHA256, sum[:], sig) != nil {
		f.t.Errorf("bad jwt signature")
	}
}

func pemOf(k *rsa.PrivateKey) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)}))
}

// setupApp makes a Home with app.env (base64 key) and a fake API.
func setupApp(t *testing.T) (*fakeAPI, string) {
	t.Helper()
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	home := t.TempDir()
	t.Setenv("HEXASHIP_HOME", home)
	env := "GITHUB_APP_ID=42\nGITHUB_APP_SLUG=hexa\nGITHUB_APP_KEY=" + base64.StdEncoding.EncodeToString([]byte(pemOf(key))) + "\n"
	os.WriteFile(filepath.Join(home, "app.env"), []byte(env), 0o600)
	f := &fakeAPI{key: key, t: t}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	old := apiBase
	apiBase = srv.URL
	t.Cleanup(func() { apiBase = old })
	return f, home
}

func TestLoginFilesAndRemint(t *testing.T) {
	f, home := setupApp(t)
	clock := time.Now()
	now = func() time.Time { return clock }
	t.Cleanup(func() { now = time.Now })
	c := New()
	ctx := context.Background()

	dir, err := c.Login(ctx, "o/n")
	if err != nil {
		t.Fatal(err)
	}
	if dir != filepath.Join(home, "gh-app", "o-n") {
		t.Fatal(dir)
	}
	di, _ := os.Stat(dir)
	fi, _ := os.Stat(filepath.Join(dir, "hosts.yml"))
	if di.Mode().Perm() != 0o700 || fi.Mode().Perm() != 0o600 {
		t.Fatalf("modes %v %v", di.Mode().Perm(), fi.Mode().Perm())
	}
	b, _ := os.ReadFile(filepath.Join(dir, "hosts.yml"))
	if !strings.Contains(string(b), "user: hexa[bot]") || !strings.Contains(string(b), "oauth_token: "+secretToken) {
		t.Fatalf("hosts.yml:\n%s", b)
	}
	// 5 minutes later: 55 left, reuse
	clock = clock.Add(5 * time.Minute)
	if _, err := c.Login(ctx, "o/n"); err != nil || f.mints.Load() != 1 {
		t.Fatalf("reuse: %v mints=%d", err, f.mints.Load())
	}
	// 12 minutes after the first: 48 left, mint again
	clock = clock.Add(7 * time.Minute)
	if _, err := c.Login(ctx, "o/n"); err != nil || f.mints.Load() != 2 {
		t.Fatalf("remint: %v mints=%d", err, f.mints.Load())
	}
	// Logout revokes with gh, using only the App's login folder (never the person's), and deletes it
	fakeGh := filepath.Join(t.TempDir(), "gh")
	os.WriteFile(fakeGh, []byte("#!/bin/sh\necho \"$GH_CONFIG_DIR|$GH_TOKEN|$*\" > \"$0.log\"\n"), 0o755)
	t.Setenv("GH_TOKEN", "the-persons-token")
	oldGh := ghBin
	ghBin = fakeGh
	t.Cleanup(func() { ghBin = oldGh })
	if err := c.Logout(ctx, "o/n"); err != nil {
		t.Fatalf("logout: %v", err)
	}
	if got, _ := os.ReadFile(fakeGh + ".log"); string(got) != dir+"||api -X DELETE installation/token\n" {
		t.Fatalf("revoke: %q", got)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("login folder still there")
	}
}

func TestLoginErrorsHideSecrets(t *testing.T) {
	f, home := setupApp(t)
	c := New()
	f.failMsg = "bad request " + secretToken
	_, err := c.Login(context.Background(), "o/n")
	if err == nil || strings.Contains(err.Error(), "SECRETTOKEN") {
		t.Fatalf("error: %v", err)
	}
	// missing install
	_, err = c.Login(context.Background(), "o/missing")
	if err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("missing: %v", err)
	}
	// broken key never quoted
	os.WriteFile(filepath.Join(home, "app.env"), []byte("GITHUB_APP_ID=1\nGITHUB_APP_KEY=-----BEGIN RSA PRIVATE KEY-----\nTOPSECRETJUNK\n"), 0o600)
	_, err = c.Login(context.Background(), "o/n")
	if err == nil || strings.Contains(err.Error(), "TOPSECRET") {
		t.Fatalf("key error: %v", err)
	}
}

func TestKeyAsPath(t *testing.T) {
	_, home := setupApp(t)
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	os.WriteFile(filepath.Join(home, "k.pem"), []byte(pemOf(key)), 0o600)
	os.WriteFile(filepath.Join(home, "app.env"), []byte("GITHUB_APP_ID=42\nGITHUB_APP_KEY=k.pem\n"), 0o600)
	if a, err := loadApp(envPath()); err != nil || a.ID != "42" {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(home, "app.env"), []byte("GITHUB_APP_ID=42\nGITHUB_APP_KEY="+filepath.Join(home, "k.pem")+"\n"), 0o600)
	if _, err := loadApp(envPath()); err != nil {
		t.Fatal("absolute path:", err)
	}
}

func TestStatus(t *testing.T) {
	setupApp(t)
	c := New()
	st, err := c.Status(context.Background(), "o/n")
	if err != nil || !st.Ready || st.Slug != "hexa" {
		t.Fatalf("%+v %v", st, err)
	}
	st, _ = c.Status(context.Background(), "o/missing")
	if !st.HasApp || st.Ready || !strings.Contains(st.InstallURL, "/apps/hexa/installations/new") {
		t.Fatalf("%+v", st)
	}
	t.Setenv("HEXASHIP_HOME", t.TempDir())
	if err := SaveLoginChoice(LoginApp); err != nil {
		t.Fatal(err)
	}
	st, _ = c.Status(context.Background(), "o/n")
	if st.HasApp || st.Ready || st.Message == "" {
		t.Fatalf("%+v", st)
	}
}

func TestAppOfAnotherAccount(t *testing.T) {
	f, _ := setupApp(t)
	c, ctx := New(), context.Background()
	if err := SaveLoginChoice(LoginApp); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []string{"", "ACME"} { // GitHub does not say, or the same account: the install link stands
		f.owner = owner
		st, err := c.Status(ctx, "acme/n")
		if err != nil || st.InstallURL == "" || !strings.Contains(st.Message, st.InstallURL) || c.Foreign(ctx, "acme/n") != "" {
			t.Fatalf("%q: %+v %v", owner, st, err)
		}
	}
	f.owner = "sam"
	st, err := c.Status(ctx, "acme/n")
	want := "The Hexaship App belongs to sam and is private, so it cannot be installed on acme. Transfer it to acme"
	if err != nil || st.Ready || st.InstallURL != "" || !strings.HasPrefix(st.Message, want) ||
		!strings.Contains(st.Message, "hexaship init --github app") || c.Foreign(ctx, "acme/n") != st.Message {
		t.Fatalf("%+v %v", st, err)
	}
	if why := c.Foreign(ctx, "o/n"); why != "" { // installed there
		t.Fatal(why)
	}
}

func TestImportApp(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	src := t.TempDir()
	os.WriteFile(filepath.Join(src, "app.env"), []byte("GITHUB_APP_ID=9\nGITHUB_APP_SLUG=s\nGITHUB_APP_KEY=\""+strings.ReplaceAll(pemOf(key), "\n", `\n`)+"\"\n"), 0o600)
	home := t.TempDir()
	t.Setenv("HEXASHIP_HOME", home)
	if err := New().ImportApp(filepath.Join(src, "app.env")); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"app.env", "app.pem"} {
		if fi, err := os.Stat(filepath.Join(home, n)); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("%s %v", n, err)
		}
	}
	if a, err := loadApp(envPath()); err != nil || a.ID != "9" || a.Slug != "s" {
		t.Fatal(err)
	}
	if err := New().ImportApp(filepath.Join(src, "app.env")); err != nil {
		t.Fatal("the same App again:", err)
	}
	os.WriteFile(filepath.Join(src, "app.env"), []byte("GITHUB_APP_ID=10\nGITHUB_APP_SLUG=s\nGITHUB_APP_KEY=\""+strings.ReplaceAll(pemOf(key), "\n", `\n`)+"\"\n"), 0o600)
	if err := New().ImportApp(filepath.Join(src, "app.env")); err == nil {
		t.Fatal("overwrote an existing app")
	}
	if a, err := loadApp(envPath()); err != nil || a.ID != "9" {
		t.Fatal("the saved App changed:", err)
	}
}

func TestSetupFlow(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	home := t.TempDir()
	t.Setenv("HEXASHIP_HOME", home)
	asked, answer := make(chan struct{}), make(chan struct{})
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/app-manifests/goodcode/conversions" {
			close(asked)
			<-answer
		}
		if r.URL.Path != "/app-manifests/goodcode/conversions" {
			w.WriteHeader(404)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"id": 77, "slug": "hexa-x", "pem": pemOf(key)})
	}))
	defer gh.Close()
	oldA, oldW := apiBase, webBase
	apiBase, webBase = gh.URL, "https://example.test"
	defer func() { apiBase, webBase = oldA, oldW }()

	var res Status
	var serr error
	finished := make(chan struct{})
	started := make(chan string, 1)
	go func() {
		res, serr = New().Setup(context.Background(), "", nil, func(u string) { started <- u })
		close(finished)
	}()
	start := <-started
	resp, err := http.Get(start)
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	m := regexp.MustCompile(`state=([A-Za-z0-9]+)"`).FindStringSubmatch(string(page))
	if m == nil || !strings.Contains(string(page), "https://example.test/settings/apps/new") ||
		!strings.Contains(string(page), "contents") || strings.Contains(string(page), "administration") {
		t.Fatalf("start page:\n%s", page)
	}
	// The App asks for exactly what Hexaship's tokens use: no issues permission.
	mv := regexp.MustCompile(`name=manifest value="([^"]*)"`).FindStringSubmatch(string(page))
	if mv == nil {
		t.Fatalf("no manifest in the start page:\n%s", page)
	}
	var manifest struct {
		Perms map[string]string `json:"default_permissions"`
	}
	if err := json.Unmarshal([]byte(html.UnescapeString(mv[1])), &manifest); err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"metadata": "read", "contents": "write", "pull_requests": "write"}; !reflect.DeepEqual(manifest.Perms, want) {
		t.Fatalf("App permissions %v, want %v", manifest.Perms, want)
	}
	cb := strings.TrimSuffix(start, "/start") + "/callback"
	status := func(url string) int {
		t.Helper()
		resp, err := http.Get(url)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if got := status(start); got != http.StatusGone { // the start page holds the state: good once
		t.Fatalf("second start page: %d", got)
	}

	// wrong state is refused and nothing is saved
	resp, _ = http.Get(cb + "?code=goodcode&state=wrong")
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(home, "app.env")); err == nil {
		t.Fatal("saved after wrong state")
	}
	select {
	case <-finished:
		t.Fatal("setup ended on a wrong state")
	default:
	}

	first := make(chan int, 1)
	go func() { first <- status(cb + "?code=goodcode&state=" + m[1]) }()
	<-asked // the first callback is at GitHub now
	for _, code := range []string{"goodcode", "other", "!"} {
		if got := status(cb + "?code=" + code + "&state=" + m[1]); got != http.StatusGone {
			t.Fatalf("second callback %s: %d", code, got)
		}
	}
	close(answer)
	if got := <-first; got != http.StatusOK {
		t.Fatalf("callback: %d", got)
	}
	<-finished
	if serr != nil || res.Slug != "hexa-x" || !strings.Contains(res.InstallURL, "/apps/hexa-x/installations/new") {
		t.Fatalf("%+v %v", res, serr)
	}
	for _, n := range []string{"app.env", "app.pem"} {
		if fi, err := os.Stat(filepath.Join(home, n)); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("%s %v", n, err)
		}
	}
	if a, err := loadApp(envPath()); err != nil || a.ID != "77" {
		t.Fatal(err)
	}
}

func TestSetupMakesTheAppUnderTheOrganization(t *testing.T) {
	d := t.TempDir()
	fake := filepath.Join(d, "gh")
	script := `#!/bin/sh
case "$2" in
users/acme) echo Organization ;;
users/sam) echo User ;;
*) echo "HTTP 404" >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(fake, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	oldGh, oldW := ghBin, webBase
	ghBin, webBase = fake, "https://example.test"
	defer func() { ghBin, webBase = oldGh, oldW }()
	t.Setenv("HEXASHIP_HOME", t.TempDir())

	for owner, want := range map[string]string{
		"acme": "/organizations/acme/settings/apps/new",
		"sam":  "/settings/apps/new",
		"gone": "/settings/apps/new", // the type cannot be read
		"":     "/settings/apps/new",
	} {
		ctx, cancel := context.WithCancel(context.Background())
		var said []string
		var page string
		_, err := New().Setup(ctx, owner, func(s string) { said = append(said, s) }, func(u string) {
			defer cancel()
			resp, err := http.Get(u)
			if err != nil {
				t.Error(err)
				return
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			page = string(b)
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("%q: %v", owner, err)
		}
		if !strings.Contains(page, `action="https://example.test`+want+`?state=`) {
			t.Fatalf("%q: want %s in\n%s", owner, want, page)
		}
		wantSaid := map[string]string{"acme": "needs an owner of acme", "gone": "Could not check whether gone"}[owner]
		if (wantSaid == "") != (len(said) == 0) || wantSaid != "" && (len(said) != 1 || !strings.Contains(said[0], wantSaid)) {
			t.Fatalf("%q: said %q", owner, said)
		}
	}
}
