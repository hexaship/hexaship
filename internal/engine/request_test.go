package engine

import "testing"

func TestTicketRequest(t *testing.T) {
	for body, want := range map[string]string{
		"Support `<!--` in templates.":    "Support `<!--` in templates.",
		"```\n<!-- kept -->\n```":         "```\n<!-- kept -->\n```",
		"In @\u200bmedia and &\u200b#64;": "In @media and &#64;",
		"a\u202eb\x00c":                   "abc",
	} {
		if got := ticketRequest("T", body); got != "T\n\n"+want {
			t.Errorf("ticketRequest(%q) = %q", body, got)
		}
	}
}
