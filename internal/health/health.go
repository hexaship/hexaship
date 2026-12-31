// Package health asks one address whether an app still answers, for the watch after a merge. It is a host-side GET like the
// gh calls: not an agent, a build or a test, and nothing a change can reach. The address is the person's, from config.json.
package health

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/hexaship/hexaship/internal/core"
)

// Timeout is how long one probe waits for an answer. Tests shorten it.
var Timeout = 10 * time.Second

// Answer is what one probe saw, in a few words. The body of the answer is never read, so it is never kept.
type Answer struct {
	Status int    // the HTTP status, 0 when nothing answered
	OK     bool   // 2xx or 3xx: a redirect is an answer, and it is not followed
	Words  string // "200 OK", "503 Service Unavailable", "no answer: timed out after 10s"
}

// Probe makes one GET to rawURL. Only http and https, no cookies, no credentials, no redirect followed, no body read.
func Probe(ctx context.Context, rawURL string) Answer {
	if err := core.CheckHealthURL(rawURL); err != nil {
		return Answer{Words: "no answer: " + err.Error()}
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return Answer{Words: "no answer: not an address"}
	}
	req.Header.Set("User-Agent", "hexaship-health-check")
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DisableKeepAlives = true
	defer tr.CloseIdleConnections()
	// No Jar: a cookie one answer sets is never sent back. A 3xx is the answer, not a step towards one.
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return Answer{Words: "no answer: " + why(ctx, err)}
	}
	resp.Body.Close() // unread
	words := fmt.Sprintf("%d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		words += ", not followed"
	}
	return Answer{Status: resp.StatusCode, OK: resp.StatusCode >= 200 && resp.StatusCode < 400, Words: words}
}

// why says in a few words why nothing answered, without the address or anything the network layer printed.
func why(ctx context.Context, err error) string {
	var dns *net.DNSError
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "timed out after " + Timeout.String()
	case ctx.Err() != nil:
		return "stopped"
	case errors.As(err, &dns):
		return "the host name did not resolve"
	}
	return "could not connect"
}
