package cli

// Everything a command prints goes through the token scrubber here, on its way out: not every stored line was scrubbed when it
// was written, and what is printed reaches outside models over MCP and logs that people share.

import (
	"encoding/json"
	"io"
	"log"
	"regexp"

	"github.com/hexaship/hexaship/internal/scrub"
)

// scrubbed passes each write on at once, so a question is not held back, with control characters dropped, so none can sit
// inside a token and hide it, and then credentials cut out. paint writes its colour codes past it.
type scrubbed struct{ w io.Writer }

func (s *scrubbed) Write(p []byte) (int, error) {
	if _, err := io.WriteString(s.w, scrub.String(dropControls(string(p)))); err != nil {
		return 0, err
	}
	return len(p), nil
}

// scrubEach scrubs what is printed from here on, the log package included; the returned func puts things back.
func (a *App) scrubEach() func() {
	out, errOut := a.Out, a.Err
	a.Out, a.Err = &scrubbed{out}, &scrubbed{errOut}
	// The log is the whole program's, so a button on the dashboard page leaves it as the dashboard command set it.
	logOut := log.Writer()
	if !a.page {
		log.SetOutput(a.Err)
	}
	return func() {
		a.Out, a.Err = out, errOut
		if !a.page {
			log.SetOutput(logOut)
		}
	}
}

var jsonString = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)

// scrubJSON scrubs what each string in b says, one string at a time: run over the whole text, a match could take the quotes
// and braces after it and leave something that is not JSON.
func scrubJSON(b []byte) []byte {
	return jsonString.ReplaceAllFunc(b, func(quoted []byte) []byte {
		var s string
		if json.Unmarshal(quoted, &s) != nil {
			return quoted
		}
		out, cut := scrub.Text(dropControls(s)) // as it would be read with them gone
		if !cut {
			return quoted
		}
		n, _ := json.Marshal(out)
		return n
	})
}
