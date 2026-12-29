package engine

// A job started from a ticket keeps that ticket up to date. The words are fixed: nothing a plan, agent or error wrote
// goes to GitHub from here (a plan goes there only when the person allowed it).

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hexaship/hexaship/internal/core"
)

// Tickets is the part of GitHub that keeps a ticket up to date. A GitHub without it leaves tickets alone.
type Tickets interface {
	TicketStatus(ctx context.Context, remote string, n int, text string) error
	CloseTicket(ctx context.Context, remote string, n int) error
}

// ticket runs after every change of state. A failure is noted and never fails the job.
func (e *Engine) ticket(ctx context.Context, id string) {
	t, ok := e.GitHub.(Tickets)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	j, err := e.Store.Job(ctx, id)
	if err != nil || j.Ticket <= 0 {
		return
	}
	if err := t.TicketStatus(ctx, j.Remote, j.Ticket, ticketText(j)); err != nil {
		e.note(ctx, id, "info", fmt.Sprintf("Could not update ticket #%d: %v. The job goes on.", j.Ticket, err))
	}
	if j.State != core.Merged {
		return
	}
	if err := t.CloseTicket(ctx, j.Remote, j.Ticket); err != nil {
		e.note(ctx, id, "info", fmt.Sprintf("Merged, but ticket #%d could not be closed: %v. Close it on GitHub.", j.Ticket, err))
	}
}

func ticketText(j *core.Job) string {
	pr := "the pull request"
	if j.PR > 0 {
		pr = fmt.Sprintf("pull request #%d", j.PR)
	}
	now := map[core.State]string{
		core.Planning: "Planning the change.",
		core.Building: "Building it.",
		core.Checking: "Checking it.",
		core.Merging:  "Merging " + pr + ".",
		core.Merged:   "Done. Merged " + pr + ".",
		core.Stopped:  "Stopped. Nothing more happens unless it is started again.",
		core.Failed:   "Something went wrong. It can be tried again.",
	}[j.State]
	if j.State == core.NeedsYou {
		switch j.Need {
		case core.NeedAnswer:
			now = "Waiting for an answer to a question."
		case core.NeedApproval:
			now = "Built and checked."
			for _, f := range j.Findings {
				if f.Step == core.StepNotTested {
					// Finding text includes a file name chosen by the builder.
					now = "NOT TESTED: Some checks did not run. See the pull request and run them before approving."
					break
				}
			}
			switch { // true later too: the comment is not rewritten when the checks finish
			case strings.HasPrefix(j.Reason, movedWords):
				now += " The " + pr + " changed afterwards, so it has to be checked again before a yes."
			case waitingWords.MatchString(j.Reason):
				now += " A yes can merge " + pr + " once its GitHub checks pass."
			default:
				now += " Waiting for a yes to merge " + pr + "."
			}
		case core.NeedPush:
			now = "Built and checked, not pushed. Waiting for a person to allow the push."
		case core.NeedConnection:
			now = "Paused until someone signs in again."
		default:
			now = "Stuck. It needs a person."
		}
	}
	return "**Hexaship:** " + now + "\n\nJob `" + j.ID + "`."
}

// what package roadmap puts in so that nobody is pinged
var unping = strings.NewReplacer("@\u200b", "@", "&\u200b", "&")

const maxRequest = 30000

// ticketRequest is a ticket's title and text as the request. The text is what GitHub shows a reader (hidden comments are
// already gone). Ticket text is anyone's text: control characters are dropped, and its length is limited.
func ticketRequest(title, text string) string {
	s := unping.Replace(title + "\n\n" + text)
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 0x20 || r >= 0x7f && r < 0xa0 || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 || r >= 0xe0000 && r <= 0xe007f {
			return -1
		}
		return r
	}, s)
	if len(s) > maxRequest {
		s = strings.ToValidUTF8(s[:maxRequest], "")
	}
	return strings.TrimSpace(s)
}
