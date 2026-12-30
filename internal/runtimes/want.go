// Package runtimes gives a box the Node version a repository asks for. What it asks is read from plain files of the default
// branch, never from the change. The box image holds one Node; any other comes from a pinned official release that this
// computer downloads once, checks against its sha256 and shares with the box read-only.
package runtimes

import (
	"encoding/json"
	"io"
	"io/fs"
	"regexp"
	"strings"
	"unicode"

	"github.com/hexaship/hexaship/internal/core"
)

const maxVersionFile = 64 << 10

// ReadNode is the Node version the files ask for: .nvmrc, else .node-version, else engines.node in package.json. It is empty
// when none names one.
func ReadNode(files fs.FS) core.NodeWant {
	for _, name := range []string{".nvmrc", ".node-version"} {
		if v := firstLine(read(files, name, maxVersionFile)); v != "" {
			return core.NodeWant{Version: tidy(v), From: name}
		}
	}
	var p struct {
		Engines struct {
			Node string `json:"node"`
		} `json:"engines"`
	}
	if json.Unmarshal(read(files, "package.json", 1<<20), &p) == nil {
		if v := strings.TrimSpace(p.Engines.Node); v != "" {
			return core.NodeWant{Version: tidy(v), From: "package.json engines.node"}
		}
	}
	return core.NodeWant{}
}

// read is a plain file of at most limit bytes, else nothing.
func read(files fs.FS, name string, limit int64) []byte {
	fi, err := fs.Stat(files, name)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > limit {
		return nil
	}
	f, err := files.Open(name)
	if err != nil {
		return nil
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, limit))
	return b
}

// firstLine is the first line that says something, without its comment.
func firstLine(b []byte) string {
	for _, l := range strings.Split(string(b), "\n") {
		l, _, _ = strings.Cut(l, "#")
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return ""
}

// tidy keeps repository text short and printable: it is shown to the person.
func tidy(s string) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > 60 {
		r = append(r[:57], []rune("...")...)
	}
	return strings.Map(func(c rune) rune {
		if !unicode.IsPrint(c) {
			return '?'
		}
		return c
	}, string(r))
}

// The names nvm takes for a release line.
var aliases = map[string]string{"lts/*": "24", "lts/krypton": "24", "lts/jod": "22", "lts/iron": "20",
	// "the newest there is" names no version: the box's own will do.
	"node": "*", "stable": "*", "latest": "*", "current": "*"}

type version [3]int

func (v version) less(o version) bool {
	for i := range v {
		if v[i] != o[i] {
			return v[i] < o[i]
		}
	}
	return false
}

// span holds the versions from lo up to, not including, hi. A nil hi has no upper end.
type span struct {
	lo version
	hi *version
}

func (s span) has(v version) bool { return !v.less(s.lo) && (s.hi == nil || v.less(*s.hi)) }

// wanted is any one of several spans.
type wanted []span

func (w wanted) has(v version) bool {
	for _, s := range w {
		if s.has(v) {
			return true
		}
	}
	return false
}

var (
	comparator = regexp.MustCompile(`^(>=|<=|>|<|=|\^|~>|~)?v?(\d{1,4}|[xX*])(?:\.(\d{1,4}|[xX*]))?(?:\.(\d{1,4}|[xX*]))?$`)
	opSpace    = regexp.MustCompile(`(>=|<=|>|<|=|\^|~>|~)\s+`)
)

// parse reads a version or a range the way npm does, for the forms repositories use: 24, v24.1.0, 24.x, >=18, ^20.19,
// ~22.1, "18 - 22", ">=18 <23" and alternatives with ||. Anything else is not read.
func parse(s string) (wanted, bool) {
	if a, ok := aliases[strings.ToLower(strings.TrimSpace(s))]; ok {
		s = a
	}
	var out wanted
	for _, alt := range strings.Split(s, "||") {
		if lo, hi, ok := strings.Cut(strings.TrimSpace(alt), " - "); ok {
			alt = ">=" + strings.TrimSpace(lo) + " <=" + strings.TrimSpace(hi)
		}
		fields := strings.Fields(opSpace.ReplaceAllString(alt, "$1"))
		if len(fields) == 0 {
			return nil, false
		}
		all := span{}
		for _, f := range fields {
			one, ok := bound(f)
			if !ok {
				return nil, false
			}
			if all.lo.less(one.lo) {
				all.lo = one.lo
			}
			if one.hi != nil && (all.hi == nil || one.hi.less(*all.hi)) {
				all.hi = one.hi
			}
		}
		out = append(out, all)
	}
	return out, true
}

// bound is the span of one comparator.
func bound(s string) (span, bool) {
	m := comparator.FindStringSubmatch(s)
	if m == nil {
		return span{}, false
	}
	var v version
	n := 0 // how many parts were named
	for i, p := range m[2:] {
		if p == "" || p == "x" || p == "X" || p == "*" {
			break
		}
		for _, c := range p {
			v[i] = v[i]*10 + int(c-'0')
		}
		n++
	}
	op := m[1]
	if n == 0 { // "*" or "x": any version, whatever stands before it but "<" and ">"
		return span{}, op != "<" && op != ">"
	}
	// next is the first version after everything v names: 24 -> 25.0.0, 24.1 -> 24.2.0, 24.1.0 -> 24.1.1.
	bump := func(i int) *version {
		o := v
		o[i]++
		for j := i + 1; j < 3; j++ {
			o[j] = 0
		}
		return &o
	}
	next := bump(n - 1)
	switch op {
	case "", "=":
		return span{lo: v, hi: next}, true
	case ">=":
		return span{lo: v}, true
	case ">":
		return span{lo: *next}, true
	case "<":
		return span{hi: &v}, true
	case "<=":
		return span{hi: next}, true
	case "~", "~>":
		if n == 1 {
			return span{lo: v, hi: next}, true
		}
		return span{lo: v, hi: bump(1)}, true
	default: // ^: the first part that is not zero stays
		i := 0
		for i < n-1 && v[i] == 0 {
			i++
		}
		return span{lo: v, hi: bump(i)}, true
	}
}
