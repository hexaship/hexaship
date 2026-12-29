package plan

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/hexaship/hexaship/internal/core"
)

const checksIntro = `You write browser checks for a web app from the request alone. You have not seen the code, and this folder is empty on purpose: do not look for the app. Return ONLY JSON, no prose, no code fence:
{"scenarios":[{"name":"...","steps":[...]}]}
Cover every behaviour a person or an outside caller could see in the request, 6 to 12 scenarios when the request has that much to see, fewer when it has less. Each scenario starts with a fresh empty app. Steps:
{"do":"open","path":"/"}
{"do":"type","field":"<words likely in the field's label>","text":"..."}   (optional "times":N repeats the text N times; it replaces the field's content using real key input)
{"do":"click","name":"<words in the button, link, tab or menu item>"}
{"do":"see","text":"..."} / {"do":"not_see","text":"..."}   visible text on the page. With "see", "at_least":N asks that the text appears N times or more
{"do":"button","name":"...","state":"enabled"|"disabled"}
{"do":"order","texts":["first on page","second on page"]}
{"do":"items","count":N}   number of list entries shown
{"do":"request","method":"POST","path":"/<an address stated below>","form":{"field":"value"},"headers":{},"status":[403]}   raw call; list every acceptable status; a successful form post may redirect, so use [200,201,204,302,303]. Form values may be {"text":"x","times":201}
{"do":"loop","from":1,"to":12,"steps":[...]}   "{i}" in any string becomes the number
{"do":"restart","env":{"NAME":"value"}}   restart the app with changed settings (memory is lost); only use it for a setting variable the request itself names
The app starts with its default settings. Ids of stored items are not known to you; assume the first stored item is 1 only when the request implies it.
Put any visible thing a person does through the page (type, click), not raw calls, wherever a person would. Use only page addresses and raw call addresses that the request or the list of how the app works today states; when an address is not stated, go through the page instead. Do not invent requirements, settings, names or exact wording that the request does not state. Form field names are unknown to you: for a raw form post use the key "*", which the runner maps to the page's one text field.
If the request has nothing a browser or an outside caller can see (for example only internal code, build setup or documentation), return {"scenarios":[]}.

The request:
`

func checksPrompt(j *core.Job) string {
	var b strings.Builder
	b.WriteString(checksIntro)
	b.WriteString(j.Request)
	b.WriteString("\n")
	b.WriteString(today(j))
	if len(j.Answers) > 0 {
		b.WriteString("\nThe person also answered:\n")
		for i, a := range j.Answers {
			if i < len(j.Plan.Questions) {
				fmt.Fprintf(&b, "- %s -> %s\n", j.Plan.Questions[i], a)
			} else {
				fmt.Fprintf(&b, "- %s\n", a)
			}
		}
	}
	if j.CheckNote != "" {
		b.WriteString(recheckAsk(j))
	}
	return b.String()
}

// recheckAsk is added when a retry came with a note: the checks are written again with the person's words, from the same
// outside view as the first time. The checks so far are given so that the ones the note leaves alone stay as they are.
func recheckAsk(j *core.Job) string {
	s := "\nThe checks were written before, and the person has asked for a retry with this note:\n" + j.CheckNote + "\n"
	if len(j.OldChecks) > 0 {
		s += "The checks so far:\n" + string(j.OldChecks) + "\n"
	}
	return s + `Write the complete list again. Keep every check the note does not touch exactly as it is (same name, same steps). Where the note says a check is wrong, or something it asks for changes what a check should see, change that check or drop it. If the note asks for something a browser or an outside caller can see and no check covers it, add one. A note that is only about how the code is written touches no check: return the checks as they were.
`
}

type step struct {
	Do      string            `json:"do"`
	Path    string            `json:"path"`
	Field   string            `json:"field"`
	Name    string            `json:"name"`
	Text    *string           `json:"text"`
	Times   *int              `json:"times"`
	AtLeast *int              `json:"at_least"`
	State   string            `json:"state"`
	Texts   []string          `json:"texts"`
	Count   *int              `json:"count"`
	Method  string            `json:"method"`
	Form    map[string]any    `json:"form"`
	Headers map[string]string `json:"headers"`
	Status  []int             `json:"status"`
	From    *int              `json:"from"`
	To      *int              `json:"to"`
	Steps   []step            `json:"steps"`
	Env     map[string]string `json:"env"`
}

// ValidateChecks accepts exactly the step vocabulary that package check runs and returns the cleaned JSON.
func ValidateChecks(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		return nil, errors.New("no JSON found")
	}
	var doc struct {
		Scenarios []struct {
			Name  string          `json:"name"`
			Steps json.RawMessage `json:"steps"`
		} `json:"scenarios"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("not valid JSON: %w", err)
	}
	if doc.Scenarios == nil {
		return nil, errors.New(`the answer must be {"scenarios":[...]}`)
	}
	if len(doc.Scenarios) > 20 {
		return nil, errors.New("at most 20 scenarios")
	}
	for i, s := range doc.Scenarios {
		if strings.TrimSpace(s.Name) == "" {
			return nil, fmt.Errorf("scenario %d has no name", i+1)
		}
		var steps []step
		if err := json.Unmarshal(s.Steps, &steps); err != nil || len(steps) == 0 {
			return nil, fmt.Errorf("scenario %q needs a list of steps", s.Name)
		}
		for _, st := range steps {
			if err := validStep(st, 0); err != nil {
				return nil, fmt.Errorf("scenario %q: %w", s.Name, err)
			}
		}
	}
	// Re-encode the original steps untouched so no field is lost.
	orig := struct {
		Scenarios []json.RawMessage `json:"scenarios"`
	}{Scenarios: []json.RawMessage{}}
	_ = json.Unmarshal(raw, &orig)
	b, err := json.Marshal(map[string]any{"scenarios": orig.Scenarios})
	if err != nil {
		return nil, err
	}
	return b, nil
}

func validStep(s step, depth int) error {
	need := func(ok bool, what string) error {
		if !ok {
			return fmt.Errorf("step %q: %s", s.Do, what)
		}
		return nil
	}
	if s.Times != nil && (*s.Times < 1 || *s.Times > 100000) {
		return fmt.Errorf("step %q: times must be between 1 and 100000", s.Do)
	}
	switch s.Do {
	case "open":
		return need(strings.HasPrefix(s.Path, "/"), "path must start with /")
	case "type":
		if err := need(s.Field != "", "field is required"); err != nil {
			return err
		}
		return need(s.Text != nil, "text is required")
	case "click":
		return need(s.Name != "", "name is required")
	case "see", "not_see":
		if err := need(s.Times == nil || *s.Times == 1 || s.AtLeast == nil, "use times or at_least, not both"); err != nil {
			return err
		}
		if s.AtLeast != nil && (s.Do != "see" || *s.AtLeast < 1) {
			return need(false, "at_least belongs to see and starts at 1")
		}
		return need(s.Text != nil && *s.Text != "", "text is required")
	case "button":
		if err := need(s.Name != "", "name is required"); err != nil {
			return err
		}
		return need(s.State == "enabled" || s.State == "disabled", `state must be "enabled" or "disabled"`)
	case "order":
		return need(len(s.Texts) >= 2, "texts needs at least two entries")
	case "items":
		return need(s.Count != nil && *s.Count >= 0, "count is required")
	case "request":
		if err := need(s.Method != "" && strings.ToUpper(s.Method) == s.Method, "method is required, in capitals"); err != nil {
			return err
		}
		if err := need(strings.HasPrefix(s.Path, "/"), "path must start with /"); err != nil {
			return err
		}
		if err := need(len(s.Status) > 0, "status must list the acceptable answers"); err != nil {
			return err
		}
		for k, v := range s.Form {
			switch x := v.(type) {
			case string:
			case map[string]any:
				if _, ok := x["text"].(string); !ok {
					return fmt.Errorf("request form value %q needs text", k)
				}
			default:
				return fmt.Errorf("request form value %q must be a string or {text,times}", k)
			}
		}
		return nil
	case "loop":
		if err := need(s.From != nil && s.To != nil && *s.To >= *s.From && *s.To-*s.From < 500, "from and to are required, at most 500 rounds"); err != nil {
			return err
		}
		if err := need(len(s.Steps) > 0 && depth < 2, "steps are required, nested at most twice"); err != nil {
			return err
		}
		for _, in := range s.Steps {
			if err := validStep(in, depth+1); err != nil {
				return err
			}
		}
		return nil
	case "restart":
		return nil
	}
	return fmt.Errorf("unknown step %q", s.Do)
}
