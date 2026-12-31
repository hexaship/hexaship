package work

import (
	"strings"
	"testing"
)

func TestPersonEnvKeepsTheirGlobalConfigAndDropsWhatRedirectsGit(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/home/me/gitconfig")
	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_CONFIG_PARAMETERS", "GIT_NAMESPACE"} {
		t.Setenv(k, "/x")
	}
	got := map[string]string{}
	for _, e := range personEnv() {
		k, v, _ := strings.Cut(e, "=")
		got[k] = v
	}
	if got["GIT_CONFIG_GLOBAL"] != "/home/me/gitconfig" {
		t.Errorf("GIT_CONFIG_GLOBAL = %q, want the person's", got["GIT_CONFIG_GLOBAL"])
	}
	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_CONFIG_PARAMETERS", "GIT_NAMESPACE"} {
		if _, ok := got[k]; ok {
			t.Errorf("%s kept", k)
		}
	}
	if got["GIT_TERMINAL_PROMPT"] != "0" {
		t.Error("GIT_TERMINAL_PROMPT not forced off")
	}
}
