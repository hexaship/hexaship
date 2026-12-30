package reporules

// Finding a key on a line the way a reader, or a loose check, would see it: behind any markup, and written with characters
// that only look like the plain ones. A hyphenated key, or an owner's key the repo's rules name, counts anywhere on the
// line. A plain word such as "approved:" or a check's "Testing:" counts only where the line starts, so that ordinary writing
// stays.

import (
	"html"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/hexaship/hexaship/internal/core"
)

// lookAlikes are letters that read as ASCII ones.
var lookAlikes = map[rune]rune{
	// Cyrillic
	'а': 'a', 'е': 'e', 'о': 'o', 'р': 'p', 'с': 'c', 'у': 'y', 'х': 'x', 'і': 'i', 'ј': 'j', 'ѕ': 's', 'ԁ': 'd', 'ԛ': 'q', 'ԝ': 'w',
	'һ': 'h', 'ӏ': 'l', 'к': 'k', 'м': 'm', 'т': 't', 'н': 'h', 'в': 'b', 'г': 'r', 'ѵ': 'v',
	'А': 'a', 'В': 'b', 'Е': 'e', 'К': 'k', 'М': 'm', 'Н': 'h', 'О': 'o', 'Р': 'p', 'С': 'c', 'Т': 't', 'У': 'y', 'Х': 'x', 'І': 'i',
	'Ј': 'j', 'Ѕ': 's', 'Ԁ': 'd', 'Ү': 'y', 'Ӏ': 'l',
	// Greek
	'α': 'a', 'ο': 'o', 'ν': 'v', 'ρ': 'p', 'ι': 'i', 'κ': 'k', 'γ': 'y', 'τ': 't', 'υ': 'u',
	'Α': 'a', 'Β': 'b', 'Ε': 'e', 'Ζ': 'z', 'Η': 'h', 'Ι': 'i', 'Κ': 'k', 'Μ': 'm', 'Ν': 'n', 'Ο': 'o', 'Ρ': 'p', 'Τ': 't', 'Υ': 'y', 'Χ': 'x',
	// Latin
	'ı': 'i', 'ɑ': 'a', 'ɡ': 'g', 'ɩ': 'i', 'ſ': 's', 'ǀ': 'l',
}

// marks are dashes and colons that read as the ASCII ones.
var marks = map[rune]rune{
	'‐': '-', '‑': '-', '‒': '-', '–': '-', '—': '-', '―': '-', '−': '-', '﹘': '-', '﹣': '-',
	'﹕': ':', '︓': ':', '꞉': ':', 'ː': ':', '∶': ':', '։': ':',
}

// fold is line in plain lower-case characters: what HTML and markdown escapes stand for, full-width forms as ASCII,
// dashes and colons as ASCII ones, and nothing that is not seen. With letters, look-alike letters too.
func fold(line string, letters bool) string {
	line = html.UnescapeString(strings.ReplaceAll(line, `\`, ""))
	return strings.ToLower(strings.Map(func(c rune) rune {
		if c >= 0xFF01 && c <= 0xFF5E { // full-width ASCII
			c -= 0xFEE0
		}
		if plain, ok := marks[c]; ok {
			return plain
		}
		if plain, ok := lookAlikes[c]; ok && letters {
			return plain
		}
		switch {
		case unicode.IsSpace(c):
			return ' '
		case unicode.IsControl(c) || unicode.In(c, unicode.Cf, unicode.Mn, unicode.Me, unicode.Other_Default_Ignorable_Code_Point):
			return -1
		}
		return c
	}, line))
}

// gap is what may stand between a key and its colon and still read as "Key:": markup, and the address of a link.
const gap = "(?:\\]\\([^()]*\\)|[ *_~`|()\\[\\]{}\"'=]|<[^<>]*>)*"

var (
	// startRe is what may stand before a key that is still where its line starts: anything that is no word (bullets, signs,
	// markup), a list number, a ticked box and a tag.
	startRe = regexp.MustCompile(`^(?:\[x\]|\d+[.)]|<[^<>]*>|[^\p{L}\p{N}])*$`)
	gapRe   = regexp.MustCompile("^" + gap + ":")
	tokenRe = regexp.MustCompile(`([\p{L}\p{N}-]+)` + gap + ":")
)

// keyHit is one place where a key is followed by a colon: the key as ownerKeys or the repo's rule spells it, and the rest of
// the line, folded.
type keyHit struct{ key, rest string }

// keyHits finds the owner keys and the keys the repo's checks read that line holds, each where it counts.
func keyHits(r core.RepoRules, line string) []keyHit {
	keys := slices.Clone(ownerKeys)
	for _, b := range r.Body {
		keys = append(keys, b.Key)
	}
	f := fold(line, true)
	texts := []string{f}
	// Emphasis inside a word is not seen ("Appr**oved-by**"), and a check may drop comments and tags before it reads
	// ("Appro<!-- -->ved-by", which a code block shows as written). The line is read each of these ways too.
	for _, t := range []string{joinWords(f), joinWords(hiddenRe.ReplaceAllString(f, ""))} {
		if !slices.Contains(texts, t) {
			texts = append(texts, t)
		}
	}
	var out []keyHit
	for _, f := range texts {
		for _, key := range keys {
			low := strings.ToLower(key)
			anywhere := strings.Contains(key, "-") ||
				IsOwnerKey(r, key) && slices.ContainsFunc(r.Body, func(b core.BodyRule) bool { return strings.EqualFold(b.Key, key) })
			for from := 0; ; {
				i := strings.Index(f[from:], low)
				if i < 0 {
					break
				}
				i += from
				from = i + 1
				if i > 0 && asciiWord(rune(f[i-1])) || !anywhere && !startRe.MatchString(f[:i]) { // part of a longer word, or of a sentence
					continue
				}
				if m := gapRe.FindString(f[i+len(low):]); m != "" {
					out = append(out, keyHit{key: key, rest: f[i+len(low)+len(m):]})
				}
			}
		}
	}
	return out
}

// hiddenRe is a comment or a tag within one line.
var hiddenRe = regexp.MustCompile(`<!--.*?-->|<[^<>]*>`)

// acrossComment is lines[i] and the line that closes a comment left open on it, as a reader that drops comments joins
// them, and how many lines that takes. It gives lines[i] alone unless the joined text holds a key neither part did.
func acrossComment(r core.RepoRules, lines []string, i int) (string, int) {
	a := strings.LastIndex(lines[i], "<!--")
	if a < 0 || strings.Contains(lines[i][a:], "-->") {
		return lines[i], 1
	}
	for k := i + 1; k < len(lines); k++ {
		_, after, closed := strings.Cut(lines[k], "-->")
		if !closed {
			continue
		}
		joined := lines[i][:a] + after
		if len(keyHits(r, joined)) > len(keyHits(r, lines[i][:a]))+len(keyHits(r, after)) {
			return joined, k - i + 1
		}
		break
	}
	return lines[i], 1
}

// emphasisRe is markdown emphasis with a word on each side of it.
var emphasisRe = regexp.MustCompile(`([\p{L}\p{N}-])[*_~]+([\p{L}\p{N}-])`)

func joinWords(s string) string {
	for {
		t := emphasisRe.ReplaceAllString(s, "$1$2")
		if t == s {
			return s
		}
		s = t
	}
}

func asciiWord(c rune) bool { return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' }

// mixed says a word before a colon mixes ASCII letters with letters or digits that could pass for others: it may be a key
// in disguise. Accented letters and scripts that look nothing like Latin are ordinary writing.
func mixed(line string) bool {
	for _, m := range tokenRe.FindAllStringSubmatch(fold(line, false), -1) {
		ascii, odd := false, false
		for _, c := range m[1] {
			switch {
			case c >= 'a' && c <= 'z':
				ascii = true
			case c > unicode.MaxASCII && (unicode.IsLetter(c) || unicode.IsDigit(c)) && !ordinary(c):
				odd = true
			}
		}
		if ascii && odd {
			return true
		}
	}
	return false
}

func ordinary(c rune) bool {
	return c >= 0xC0 && c <= 0x24F || c >= 0x1E00 && c <= 0x1EFF || // accented Latin
		unicode.In(c, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul, unicode.Arabic, unicode.Hebrew,
			unicode.Thai, unicode.Devanagari, unicode.Bengali, unicode.Tamil) || strings.ContainsRune("µºªー々", c) // units and marks
}

// OwnerLine says line holds what only a person may write. Hexaship cuts every such line from its own text (Sanitize), so
// wherever one is, a person put it there.
func OwnerLine(r core.RepoRules, line string) bool {
	return slices.ContainsFunc(keyHits(r, line), func(h keyHit) bool { return IsOwnerKey(r, h.key) })
}

// Sanitize cuts out of text Hexaship wrote every line holding what only a person may write, wherever it sits (a quoted
// request included): it would read as the person's. A line holding a key the repo's checks read is cut too: from that text
// it would count without having passed Lines. So is one that may hold either in disguise. It says whether it cut one.
func Sanitize(r core.RepoRules, text string) (string, bool) {
	lines := strings.Split(breaks.Replace(text), "\n")
	cut := false
	for i := 0; i < len(lines); i++ {
		l, n := acrossComment(r, lines, i)
		// A key may end its line and have the colon open the next: the two are read as one, and both go.
		if n == 1 && i+1 < len(lines) && gapRe.MatchString(fold(lines[i+1], true)) && len(keyHits(r, l+":")) > len(keyHits(r, l)) {
			l, n = l+":", 2
		}
		says := ""
		switch {
		case OwnerLine(r, l) || mixed(l):
			says = LeftOut
		case len(keyHits(r, l)) > 0:
			says = LeftOutRead
		default:
			continue
		}
		for k := range n {
			lines[i+k] = says
		}
		cut = true
		i += n - 1
	}
	return strings.Join(lines, "\n"), cut
}

var (
	hexRe    = regexp.MustCompile(`[0-9a-f]{7,}`)
	markupRe = regexp.MustCompile("<[^<>]*>|[ *_~`|\\[\\]()\"'>-]")
)

// trailers are owner keys that credit or certify and approve nothing.
var trailers = []string{"co-authored-by", "signed-off-by"}

// Stale is the keys, of the lines only a person may write that the repo's checks read, that body holds with no line naming
// head: each such line may be left from an earlier version. When the rules could not be read, which lines the checks read is
// not known, and every key that always means an approval counts.
func Stale(r core.RepoRules, body, head string) []string {
	var keys []string
	held, current := map[string]bool{}, map[string]bool{}
	for _, l := range strings.Split(breaks.Replace(body), "\n") {
		for _, h := range keyHits(r, l) {
			key := h.key
			i := slices.IndexFunc(r.Body, func(b core.BodyRule) bool { return strings.EqualFold(b.Key, h.key) })
			if i >= 0 {
				key = r.Body[i].Key // as the repo spells it
			}
			if i < 0 && (!r.Unreadable || slices.Contains(trailers, h.key)) || !IsOwnerKey(r, h.key) ||
				markupRe.ReplaceAllString(h.rest, "") == "" {
				continue
			}
			if !held[key] {
				held[key], keys = true, append(keys, key)
			}
			if slices.ContainsFunc(hexRe.FindAllString(h.rest, -1), func(x string) bool { return strings.HasPrefix(head, x) }) {
				current[key] = true
			}
		}
	}
	return slices.DeleteFunc(keys, func(k string) bool { return current[k] })
}
