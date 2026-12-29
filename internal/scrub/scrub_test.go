package scrub

import (
	"bytes"
	"strings"
	"testing"
)

// Made up, and put together at run time so no scanner takes this file for a leak.
var (
	ghp  = "ghp_" + strings.Repeat("a1B2c3", 6)
	fake = []string{
		ghp,
		"gho_" + strings.Repeat("x9", 18),
		"ghu_" + strings.Repeat("x9", 18),
		"ghs_" + strings.Repeat("x9", 18),
		"ghr_" + strings.Repeat("x9", 18),
		"github_pat_" + strings.Repeat("A1_b", 10),
		"eyJhbGciOi" + "JSUzI1NiJ9.eyJpc3MiOiIxIn0.c2lnbmF0dXJl",
		"sk-ant-" + "api03-" + strings.Repeat("Zz9", 10),
		"sk-" + "proj-" + strings.Repeat("Qw3", 10),
		"xoxb-" + "1234567890-abcdefgh",
		"xoxp-" + "1234567890-abcdefgh",
		"AKIA" + "ABCDEFGH12345678",
		"-----BEGIN RSA PRIVATE " + "KEY-----\nMIIEsecretbody\n-----END RSA PRIVATE KEY-----",
	}
)

func TestShapes(t *testing.T) {
	for _, s := range fake {
		got, hit := Text("before " + s + " after")
		if !hit || got != "before [removed] after" {
			t.Errorf("%q: %v %q", s, hit, got)
		}
	}
	for _, before := range []string{`x\n`, "q=%3D", "_", "9"} {
		if got := String(before + ghp); got != before+Mark {
			t.Errorf("after %q: %q", before, got)
		}
	}
	got := String("fatal: https://x-access-token:0123456789abcdef@github.com/o/r.git refused")
	if got != "fatal: https://[removed]@github.com/o/r.git refused" {
		t.Errorf("link: %q", got)
	}
}

func TestOrdinaryTextStays(t *testing.T) {
	for _, s := range []string{
		"task-force-for-the-quarterly-report-and-more", "disk-usage-is-high-on-this-machine-today",
		"--- FAIL: TestLaughs_AtTheEnd (0.00s)", "--sk-color-primary-500-hover-state: #fff", ".x { --sk-spacing-2: 4px }",
		"sk-loading-spinner-container-large",
		"http://localhost:8080/a@b", "git@github.com:o/r.git", "0123456789abcdef0123456789abcdef01234567",
		"sk-short", "the highs_and lows",
	} {
		if got, hit := Text(s); hit || got != s {
			t.Errorf("%q became %q", s, got)
		}
	}
}

func TestKnownValue(t *testing.T) {
	Add("plain-looking-value-123", "short")
	if got := String("it is plain-looking-value-123, short"); got != "it is [removed], short" {
		t.Errorf("%q", got)
	}
}

func TestWriterSplitWrites(t *testing.T) {
	Add("split-known-value-456")
	for _, s := range append([]string{"split-known-value-456"}, fake...) {
		var out bytes.Buffer
		w := NewWriter(&out)
		text := "one " + s + " two\nlast " + s
		for i := range len(text) {
			if _, err := w.Write([]byte{text[i]}); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		want := "one [removed] two\nlast [removed]"
		if strings.Contains(s, "\n") { // a key block says how many lines went
			want = "one [removed]\n[removed 2 lines]\n two\nlast [removed]\n[removed 2 lines]\n"
		}
		if out.String() != want {
			t.Errorf("%q: %q", s, out.String())
		}
	}
}

func TestWriterUnfinishedKey(t *testing.T) {
	for _, kind := range []string{"PRIVATE KEY", "PGP PRIVATE KEY BLOCK", "OPENSSH PRIVATE KEY"} {
		var out bytes.Buffer
		w := NewWriter(&out)
		w.Write([]byte("-----BEGIN " + kind + "-----\n" + strings.Repeat("MIIEbody\n", maxPEM) + "the log goes on\n"))
		want := "[removed]\n[removed 120 lines; no end of the key was seen, so the log goes on from here]\nthe log goes on\n"
		if got := out.String(); got != want {
			t.Errorf("%s: %q", kind, got)
		}
	}
}

func TestWriterKeyCutOffAtClose(t *testing.T) {
	var out bytes.Buffer
	w := NewWriter(&out)
	w.Write([]byte("-----BEGIN PRIVATE " + "KEY-----\nMIIEbody\nMIIEmore"))
	w.Close()
	if got := out.String(); got != "[removed]\n[removed 2 lines]\n" {
		t.Errorf("%q", got)
	}
}

// Only a private key drops the lines that follow.
func TestWriterOtherBlocksDropNoLines(t *testing.T) {
	var out bytes.Buffer
	w := NewWriter(&out)
	w.Write([]byte("-----BEGIN CERTIFICATE-----\nthe log goes on\n"))
	if got := out.String(); got != "[removed]\nthe log goes on\n" {
		t.Errorf("%q", got)
	}
}

func written(text string, chunk int) string {
	var out bytes.Buffer
	w := NewWriter(&out)
	for i := 0; i < len(text); i += chunk {
		w.Write([]byte(text[i:min(i+chunk, len(text))]))
	}
	w.Close()
	return out.String()
}

// A long line is cut in pieces: wherever a secret falls, none of it gets through, even with nowhere good to cut.
func TestWriterLongLine(t *testing.T) {
	const value = "known-value-with-no-shape-789"
	Add(value)
	at := maxLine - keep
	for _, secret := range []string{ghp, value, "sk-ant-" + strings.Repeat("Zz9", 40), "xoxb-" + strings.Repeat("12", 40)} {
		for _, pad := range []string{"#", "# "} {
			for _, start := range []int{at - len(secret) - 1, at - len(secret) + 1, at - 9, at - 1, at, at + 1, maxLine - 9, 3 * at} {
				before := strings.Repeat(pad, start)[:start]
				after := strings.Repeat("#", maxLine+keep)
				for _, chunk := range []int{1000, 1 << 20} {
					got := written(before+secret+after, chunk)
					if got != before+Mark+after {
						t.Fatalf("%.12s at %d, chunk %d, pad %q: %d bytes, secret start there: %v",
							secret, start, chunk, pad, len(got), strings.Contains(got, secret[:9]))
					}
				}
			}
		}
	}
}

// A link is only known for one with its scheme and its @, so a cut must leave all three in one piece.
func TestWriterLongLineLinkPassword(t *testing.T) {
	const pw = "hunter2SuperSecretPw"
	link, clean := "https://deploy:"+pw+"@example.com/repo", "https://[removed]@example.com/repo"
	at := maxLine - keep
	starts := []int{61420} // as found in review: the cut fell just after the scheme
	for start := at - len(link) - 2; start <= at+2; start++ {
		starts = append(starts, start)
	}
	for _, pad := range []string{"x", "# "} {
		for _, start := range starts {
			before, after := strings.Repeat(pad, start)[:start]+" ", " "+strings.Repeat("y", 4196)
			// A line that arrives whole is not cut, so it comes in pieces, and once with no end.
			for _, chunk := range []int{1000, 1 << 20} {
				end := ""
				if chunk == 1000 {
					end = "\n"
				}
				if got := written(before+link+after+end, chunk); got != before+clean+after+end {
					t.Fatalf("link at %d, pad %q, chunk %d: password there: %v, %d bytes",
						start, pad, chunk, strings.Contains(got, pw[:7]), len(got))
				}
			}
		}
	}
}

// Letters and digits right up against a known value, and no break anywhere.
func TestWriterLongLineKnownValueInsideAWord(t *testing.T) {
	const value = "another-value:with/breaks=inside"
	Add(value)
	for _, start := range []int{maxLine - keep - 9, maxLine - keep - len(value) + 3} {
		text := strings.Repeat("x", start) + value + strings.Repeat("x", 2*maxLine)
		if got := written(text, 1000); got != strings.Replace(text, value, Mark, 1) {
			t.Errorf("at %d: %d bytes", start, len(got))
		}
	}
}

func TestWriterTokenLongerThanALine(t *testing.T) {
	long := "ghp_" + strings.Repeat("a1", maxLine)
	for _, chunk := range []int{1000, 1 << 20} {
		if got := written("see "+long+" end\n", chunk); got != "see [removed] end\n" {
			t.Errorf("chunk %d: %d bytes %.80q", chunk, len(got), got)
		}
	}
}

func TestShorterKnownValueInsideALongerOne(t *testing.T) {
	Add("inner-part-000", "outer-"+"inner-part-000-outer")
	if got := String("a outer-inner-part-000-outer b inner-part-000"); got != "a [removed] b [removed]" {
		t.Errorf("%q", got)
	}
}

func TestAll(t *testing.T) {
	type in struct {
		A    string
		B    []string
		C    *struct{ D string }
		keep string
	}
	v := in{A: ghp, B: []string{"ok", ghp}, C: &struct{ D string }{ghp}, keep: ghp}
	All(&v)
	if v.A != Mark || v.B[0] != "ok" || v.B[1] != Mark || v.C.D != Mark || v.keep != ghp {
		t.Errorf("%+v %+v", v, *v.C)
	}
}
