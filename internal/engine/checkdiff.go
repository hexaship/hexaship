package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

type scenario struct {
	Name  string          `json:"name"`
	Steps json.RawMessage `json:"steps"`
}

func scenarios(raw []byte) ([]scenario, error) {
	var doc struct {
		Scenarios []scenario `json:"scenarios"`
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return doc.Scenarios, nil
}

func compact(raw json.RawMessage) string {
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil {
		return string(raw)
	}
	return b.String()
}

// aboutAccessOrData: checks about who may do what, signing in, or keeping and losing data. A rewrite never drops one; it may
// change it, so a wrong one is mended, not removed.
var aboutAccessOrData = regexp.MustCompile(`(?i)\b(admin|permission|allow|forbid|denied|deny|unauthori|login|log in|sign.?in|password|owner|only|role|access|private|delet|remov|los[et]|loss|persist|surviv|keep|kept|sav|stor|data)`)

func sensitive(s scenario) bool {
	if aboutAccessOrData.MatchString(s.Name) {
		return true
	}
	var walk func(raw json.RawMessage) bool
	walk = func(raw json.RawMessage) bool {
		var steps []struct {
			Do     string          `json:"do"`
			Status []int           `json:"status"`
			Steps  json.RawMessage `json:"steps"`
		}
		if json.Unmarshal(raw, &steps) != nil {
			return false
		}
		for _, st := range steps {
			if st.Do == "request" && len(st.Status) > 0 && !slices.ContainsFunc(st.Status, func(c int) bool { return c != 401 && c != 403 }) {
				return true
			}
			if len(st.Steps) > 0 && walk(st.Steps) {
				return true
			}
		}
		return false
	}
	return walk(s.Steps)
}

// compareChecks says which of the old checks are gone from the new ones and which changed, by name and content, one plain
// sentence each, and refuses a rewrite that takes away every check, more than half of them (rounded up, as the reviewer's own
// limit), or any check about permissions or data loss. The limits count against the OLD set.
func compareChecks(old, now []byte) (notes []string, refuse string, err error) {
	was, err := scenarios(old)
	if err != nil {
		return nil, "", err
	}
	is, err := scenarios(now)
	if err != nil {
		return nil, "", err
	}
	byName := map[string]scenario{}
	for _, s := range is {
		byName[s.Name] = s
	}
	dropped := 0
	for _, o := range was {
		n, ok := byName[o.Name]
		switch {
		case !ok:
			if sensitive(o) {
				return nil, fmt.Sprintf("Your note would take away the check %q, which is about who may do what or about losing data. "+
					"Hexaship keeps it. Say how it should change instead and run `hexaship retry` again.", oneLine(o.Name)), nil
			}
			dropped++
			notes = append(notes, fmt.Sprintf("Check %q was dropped on your retry note: it was not kept in the checks written again.", oneLine(o.Name)))
		case compact(n.Steps) != compact(o.Steps):
			notes = append(notes, fmt.Sprintf("Check %q was changed on your retry note: its steps are not what they were.", oneLine(o.Name)))
		}
	}
	if len(was) > 0 && (len(is) == 0 || dropped > (len(was)+1)/2) {
		return nil, "Your note would take away most of the browser checks. Hexaship keeps them. Say which check is wrong and run `hexaship retry` again.", nil
	}
	return notes, "", nil
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "`", "")), " ")
}
