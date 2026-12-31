package engine

// Which hosts a job's last check asked for and was not given (package gate). The host alone writes this note: the job's
// page offers to allow these and no others, so no words of an agent can put a button there.

import (
	"context"
	"strings"

	"github.com/hexaship/hexaship/internal/core"
)

// askedHostsEvent holds those hosts, space separated, for the latest run of the checks; bookkeeping.
const askedHostsEvent = "asked-hosts"

// keepAskedHosts replaces the note with what this run found, which may be nothing.
func (e *Engine) keepAskedHosts(ctx context.Context, id string, hosts []string) {
	if len(hosts) > 0 || e.eventText(ctx, id, askedHostsEvent) != "" {
		e.note(ctx, id, askedHostsEvent, strings.Join(hosts, " "))
	}
}

// AskedHosts is the note in a job's events.
func AskedHosts(events []core.Event) []string {
	last := ""
	for _, ev := range events {
		if ev.Kind == askedHostsEvent {
			last = ev.Text
		}
	}
	return strings.Fields(last)
}
