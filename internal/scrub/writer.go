package scrub

import (
	"bytes"
	"fmt"
	"io"
	"regexp"
	"strings"
	"sync"
)

const (
	maxLine = 64 << 10 // a longer line is passed on in pieces
	keep    = 4 << 10  // held back of a long line, so a token is not cut in two
	// maxPEM is how many lines are dropped after the start of a key that never ends; an 8192-bit RSA key is about 100.
	maxPEM = 120
	// breaks are what a long line is best cut after: none of them is part of a token.
	breaks = " \t\r\"',=&;:/?"
)

var (
	keyBegin = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY[A-Z0-9 ]*-----`)
	pemEnd   = regexp.MustCompile(`-----END [A-Z0-9 ]+-----`)
)

// Writer passes text on a whole line at a time, scrubbed, so a secret written in pieces is still seen. Close writes out an
// unfinished last line; it does not close what is underneath.
type Writer struct {
	mu      sync.Mutex
	w       io.Writer
	buf     []byte
	pem     int  // lines of a key block still to drop
	dropped int  // lines of it dropped so far
	skip    bool // drop the rest of a token too long to hold
}

// NewWriter scrubs everything written through it on the way to w.
func NewWriter(w io.Writer) *Writer { return &Writer{w: w} }

func (s *Writer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buf = append(s.buf, p...)
	s.skipToken()
	for {
		i := bytes.IndexByte(s.buf, '\n')
		if i < 0 {
			break
		}
		line := s.buf[:i]
		s.buf = s.buf[i+1:]
		if err := s.emit(string(line), "\n"); err != nil {
			return 0, err
		}
	}
	for len(s.buf) > maxLine {
		if err := s.cut(); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

// cut passes on the start of a line too long to hold, ending before any secret that would be cut in two.
func (s *Writer) cut() error {
	window := string(s.buf[:maxLine])
	at := maxLine - keep
	if i := strings.LastIndexAny(window[:at], breaks); i > 0 {
		at = i + 1
	}
	long := false
	for _, sp := range find(window, true) {
		if sp[0] < at && at < sp[1] {
			if sp[0] > 0 {
				at = sp[0]
			} else { // it is at the very start: take all of it
				at, long = sp[1], sp[1] == len(window)
			}
			break
		}
	}
	s.buf = s.buf[at:]
	if err := s.emit(window[:at], ""); err != nil {
		return err
	}
	if long {
		s.skip = true
		s.skipToken()
	}
	return nil
}

// skipToken drops what is left of a token whose start was already replaced.
func (s *Writer) skipToken() {
	if !s.skip {
		return
	}
	s.buf = bytes.TrimLeftFunc(s.buf, func(r rune) bool {
		return r == '_' || r == '-' || r == '.' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
	})
	s.skip = len(s.buf) == 0
}

// Close writes what is left of an unfinished line.
func (s *Writer) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.skip = false
	if len(s.buf) > 0 {
		line := string(s.buf)
		s.buf = nil
		if err := s.emit(line, ""); err != nil {
			return err
		}
	}
	if s.pem > 0 {
		s.pem = 0
		return s.sayDropped("")
	}
	return nil
}

// sayDropped tells the reader of the log that lines are missing.
func (s *Writer) sayDropped(more string) error {
	if s.dropped == 0 {
		return nil
	}
	n := s.dropped
	s.dropped = 0
	_, err := fmt.Fprintf(s.w, "[removed %d lines%s]\n", n, more)
	return err
}

func (s *Writer) emit(line, end string) error {
	if s.pem > 0 {
		loc := pemEnd.FindStringIndex(line)
		s.dropped++
		if loc == nil {
			if s.pem--; s.pem > 0 {
				return nil
			}
			return s.sayDropped("; no end of the key was seen, so the log goes on from here")
		}
		s.pem = 0
		if err := s.sayDropped(""); err != nil {
			return err
		}
		if line = line[loc[1]:]; line == "" {
			return nil
		}
	}
	// Only a private key has lines worth hiding; a certificate or public key without an end costs no log.
	if all := keyBegin.FindAllStringIndex(line, -1); all != nil && !pemEnd.MatchString(line[all[len(all)-1][1]:]) {
		s.pem, s.dropped = maxPEM, 0
	}
	_, err := io.WriteString(s.w, String(line)+end)
	return err
}
