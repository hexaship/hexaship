// Package scrub cuts credentials out of text before it is logged, stored, shown or published. It knows two things: the
// shapes of common tokens and keys, and the exact values this process has been told about (Add). Neither is proof: a
// password or a key of an unknown shape goes through.
package scrub

import (
	"cmp"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// Mark stands where a credential was.
const Mark = "[removed]"

// kept starts a pattern whose first group is what may stand before a token: it is matched but left in place. A written-out
// \n or %3D ends in a letter and still counts.
const kept = `\\[nrt]|%[0-9A-Fa-f]{2}`

// shapes are the known tokens and keys. A first group, if there is one, is not part of the secret.
var shapes = []struct {
	has   string // a text with none of this has no match; looking for it first is much faster
	re    *regexp.Regexp
	digit bool // only with a digit in it: names in code and style sheets look like it otherwise
}{
	{has: "sk-ant-", re: regexp.MustCompile(`sk-ant-[A-Za-z0-9_-]{6,}`)},
	{has: "sk-", re: regexp.MustCompile(`(^|[^A-Za-z0-9_-]|` + kept + `)sk-[A-Za-z0-9_-]{20,}`), digit: true},
	{has: "gh", re: regexp.MustCompile(`(^|[^A-Za-z]|` + kept + `)gh[pousr]_[A-Za-z0-9_]{6,}`)}, // not the end of a word, as in TestLaughs_
	{has: "github_pat_", re: regexp.MustCompile(`github_pat_[A-Za-z0-9_]{6,}`)},
	{has: "eyJ", re: regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}(?:\.[A-Za-z0-9_-]*)?`)},
	{has: "eyJ", re: regexp.MustCompile(`eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}(?:\.[A-Za-z0-9_-]*)?`)},
	{has: "xox", re: regexp.MustCompile(`\bxox[a-z]-[A-Za-z0-9-]{6,}`)},
	{has: "AKIA", re: regexp.MustCompile(`\bAKIA[0-9A-Z]{8,}`)},
	{has: "-----BEGIN ", re: regexp.MustCompile(`-----BEGIN [A-Z0-9 ]+-----[\s\S]*?(?:-----END [A-Z0-9 ]+-----|$)`)},
}

// urlLogin is a user and password written into a link; the start of the link, its first group, stays.
var urlLogin = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)[^/\s:@"']*:[^/\s@"']+@`)

// minKnown keeps a stray short value from cutting ordinary words apart.
const minKnown = 8

var (
	mu    sync.RWMutex
	known = map[string]bool{}
)

// Add remembers exact secret values, whatever they look like. Short ones are ignored.
func Add(values ...string) {
	mu.Lock()
	defer mu.Unlock()
	for _, v := range values {
		if v = strings.TrimSpace(v); len(v) >= minKnown {
			known[v] = true
		}
	}
}

// Text replaces credentials with Mark and says whether it did.
func Text(s string) (string, bool) { return With(s, Mark) }

// String is Text for when it does not matter whether anything was cut.
func String(s string) string {
	out, _ := With(s, Mark)
	return out
}

// With is Text with the caller's own mark.
func With(s, mark string) (string, bool) {
	spans := find(s, false)
	if len(spans) == 0 {
		return s, false
	}
	var out strings.Builder
	done := 0
	for _, sp := range spans {
		out.WriteString(s[done:sp[0]])
		out.WriteString(mark)
		done = sp[1]
	}
	out.WriteString(s[done:])
	return out.String(), true
}

// find says where the secrets in s are, as start and end, in order. All are looked for in s as it is, and those that
// overlap are one, so no value or shape can hide part of another from being seen. whole is for choosing where a long line
// may be cut: a link's password is then given with all that is needed to know it for one, from the scheme to the @.
func find(s string, whole bool) [][2]int {
	var all [][2]int
	mu.RLock()
	for v := range known {
		for from := 0; ; {
			i := strings.Index(s[from:], v)
			if i < 0 {
				break
			}
			all = append(all, [2]int{from + i, from + i + len(v)})
			from += i + 1
		}
	}
	mu.RUnlock()
	for _, sh := range shapes {
		if !strings.Contains(s, sh.has) {
			continue
		}
		for _, m := range sh.re.FindAllStringSubmatchIndex(s, -1) {
			start := m[0]
			if len(m) > 2 && m[3] >= 0 {
				start = m[3]
			}
			if sh.digit && !strings.ContainsAny(s[start:m[1]], "0123456789") {
				continue
			}
			all = append(all, [2]int{start, m[1]})
		}
	}
	if strings.Contains(s, "://") {
		for _, m := range urlLogin.FindAllStringSubmatchIndex(s, -1) {
			if whole {
				all = append(all, [2]int{m[0], m[1]})
			} else {
				all = append(all, [2]int{m[3], m[1] - 1}) // the @ stays
			}
		}
	}
	slices.SortFunc(all, func(a, b [2]int) int { return cmp.Compare(a[0], b[0]) })
	merged := all[:0]
	for _, sp := range all {
		if n := len(merged); n > 0 && sp[0] < merged[n-1][1] {
			merged[n-1][1] = max(merged[n-1][1], sp[1])
			continue
		}
		merged = append(merged, sp)
	}
	return merged
}

// All scrubs, in place, every exported string reachable from what the pointers point at.
func All(ptrs ...any) {
	for _, p := range ptrs {
		walk(reflect.ValueOf(p))
	}
}

func walk(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			walk(v.Elem())
		}
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				walk(v.Field(i))
			}
		}
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			walk(v.Index(i))
		}
	case reflect.String:
		if v.CanSet() {
			v.SetString(String(v.String()))
		}
	}
}
