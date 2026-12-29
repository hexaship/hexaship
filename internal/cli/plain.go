package cli

import (
	"io"
	"strings"
)

// plainWriter drops control characters: much of what we print was written by an agent or a repo, and must not be able to
// move the cursor, recolour or retype anything in the person's terminal.
type plainWriter struct{ w io.Writer }

func (p plainWriter) Write(b []byte) (int, error) {
	if _, err := io.WriteString(p.w, dropControls(string(b))); err != nil {
		return 0, err
	}
	return len(b), nil
}

// dropControls removes control and text direction characters; new lines and tabs stay.
func dropControls(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 0x20 || r >= 0x7f && r < 0xa0 || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 {
			return -1
		}
		return r
	}, s)
}
