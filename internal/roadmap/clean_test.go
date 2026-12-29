package roadmap

import (
	"strings"
	"testing"
)

func TestCleanPingsNobody(t *testing.T) {
	for in, want := range map[string]string{
		"Print rules go in `a.css @media print` only": "Print rules go in `a.css @\u200bmedia print` only",
		"_@octocat_":               "_@\u200boctocat_",
		"`x`@octocat":              "`x`@\u200boctocat",
		"&#64;octocat":             "&\u200b#64;octocat",
		"&#x40;a &commat;b &#064;": "&\u200b#x40;a &\u200bcommat;b &\u200b#064;",
		"@\u200boctocat":           "@\u200boctocat",
		"a\U000E0041\U000E007Fb":   "ab",
	} {
		if got := clean(in); got != want {
			t.Errorf("clean(%q) = %q, want %q", in, got, want)
		}
	}
	if oneLine("\U000E0041 ") != "" || strings.Contains(clean("x<!-- y"), "<!--") {
		t.Error("left something hidden")
	}
}
