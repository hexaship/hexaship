package plan

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hexaship/hexaship/internal/core"
)

func today(j *core.Job) string {
	if len(j.Plan.Today) == 0 {
		return ""
	}
	return "\nHow the app works today, before the change:\n- " + strings.Join(j.Plan.Today, "\n- ") + "\n"
}

// stated is everything the check writer was told.
func stated(j *core.Job) string {
	return j.Request + "\n" + strings.Join(j.Answers, "\n") + "\n" + strings.Join(j.Plan.Today, "\n")
}

// knownPaths refuses raw calls to an address nobody stated: the writer has not seen the code, so it would be a guess.
func knownPaths(checks json.RawMessage, j *core.Job) error {
	var doc struct {
		Scenarios []struct {
			Name  string `json:"name"`
			Steps []step `json:"steps"`
		} `json:"scenarios"`
	}
	if err := json.Unmarshal(checks, &doc); err != nil {
		return err
	}
	told := stated(j)
	var walk func(name string, ss []step) error
	walk = func(name string, ss []step) error {
		for _, s := range ss {
			if s.Do == "request" && !isTold(told, s.Method, s.Path) {
				return fmt.Errorf("scenario %q calls %s %s, which neither the request nor the list of how the app works today states; go through the page or leave it out", name, s.Method, s.Path)
			}
			if err := walk(name, s.Steps); err != nil {
				return err
			}
		}
		return nil
	}
	for _, sc := range doc.Scenarios {
		if err := walk(sc.Name, sc.Steps); err != nil {
			return err
		}
	}
	return nil
}

// isTold compares the fixed first part of the path, so /notes/1/delete matches a stated /notes/{id}/delete. "/" alone says
// nothing, so it needs its method next to it.
func isTold(told, method, path string) bool {
	path, _, _ = strings.Cut(path, "?")
	first := strings.SplitN(strings.Trim(path, "/"), "/", 2)[0]
	if first == "" {
		return method == "GET" || strings.Contains(told, method+" / ") || strings.Contains(told, method+" /\n") || strings.HasSuffix(told, method+" /")
	}
	return strings.Contains(told, "/"+first)
}

func checkNames(checks json.RawMessage) []string {
	var doc struct {
		Scenarios []struct {
			Name string `json:"name"`
		} `json:"scenarios"`
	}
	_ = json.Unmarshal(checks, &doc)
	var out []string
	for _, s := range doc.Scenarios {
		out = append(out, s.Name)
	}
	return out
}

const reviewSchema = `{"type":"object","additionalProperties":false,"required":["wrong"],
"properties":{"wrong":{"type":"array","items":{"type":"object","additionalProperties":false,"required":["name","why"],
 "properties":{"name":{"type":"string"},"why":{"type":"string"}}}}}}`

func reviewPrompt(j *core.Job, checks json.RawMessage) string {
	return `Another tester wrote browser checks from a request without seeing the code. Find the WRONG ones: checks that a correct change, built exactly as requested, could still fail. Answer with JSON only: {"wrong":[{"name":"<exact scenario name>","why":"..."}]}, or {"wrong":[]}.
A check is wrong when it demands wording, addresses, labels, order, counts or answers that nobody stated; when it waits for time to pass; when its steps cannot reach what it wants to see; or when it misreads the request.
A check is also wrong when it needs a button, link or field that neither exists today (the list "How the app works today" below is the only source of what controls exist) nor is something the request asks to add. Drop it, and in "why" say in one plain sentence which control is missing.
A check is not wrong because it is strict about something the request does state, or because it repeats another. Do not drop a check about who may do what, safety or data loss unless it plainly contradicts the request or needs a control that does not exist today and is not asked for; the missing-control rule above always wins, even for a check about permissions.
How steps read: "type" replaces the field's content; "times":N repeats the text N times as one string; "see" looks for text on the page and "at_least":N wants it N times; "items" counts list entries; "status" lists every acceptable answer; every scenario starts with a fresh empty app.

The request:
` + asked(j) + "\nThe checks:\n" + string(checks) + "\n"
}

func asked(j *core.Job) string {
	s := j.Request + "\n"
	for _, a := range j.Answers {
		s += "Answer from the person: " + a + "\n"
	}
	if j.CheckNote != "" {
		s += "Note from the person on a retry: " + j.CheckNote + "\n"
	}
	return s + today(j)
}

// dropWrong removes the named checks and says why, one plain sentence each. Throwing out everything is refused: then the
// reviewer, not the checks, is off. So is throwing out more than half of them (rounded up).
func dropWrong(checks json.RawMessage, names []string, raw json.RawMessage) (json.RawMessage, []string, error) {
	var v struct {
		Wrong []struct{ Name, Why string } `json:"wrong"`
	}
	if len(raw) == 0 {
		return nil, nil, fmt.Errorf("no JSON found")
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, nil, fmt.Errorf("not valid JSON: %w", err)
	}
	known, why := map[string]bool{}, map[string]string{}
	for _, n := range names {
		known[n] = true
	}
	for _, w := range v.Wrong {
		if !known[w.Name] {
			return nil, nil, fmt.Errorf("there is no scenario named %q", w.Name)
		}
		if _, ok := why[w.Name]; !ok {
			why[w.Name] = w.Why
		}
	}
	var doc struct {
		Scenarios []json.RawMessage `json:"scenarios"`
	}
	if err := json.Unmarshal(checks, &doc); err != nil {
		return nil, nil, err
	}
	keep := []json.RawMessage{}
	var notes []string
	for i, s := range doc.Scenarios {
		w, drop := why[names[i]]
		if !drop {
			keep = append(keep, s)
			continue
		}
		w = oneLine(w)
		if w == "" {
			w = "it could fail on a correct change"
		}
		if !strings.HasSuffix(w, ".") {
			w += "."
		}
		notes = append(notes, "Left out: "+oneLine(names[i])+": "+w)
	}
	if len(keep) == 0 {
		return nil, nil, fmt.Errorf("not every check can be wrong; keep the ones that follow from the request")
	}
	if len(notes) > (len(names)+1)/2 {
		return nil, nil, fmt.Errorf("at most half of the checks can be wrong; keep the ones that follow from the request")
	}
	out, err := json.Marshal(map[string]any{"scenarios": keep})
	return out, notes, err
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "`", "")), " ")
}
