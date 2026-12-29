package work

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

// Finder is what Holds looks for: each of Exact as written, and any text that matches Shape. Every match of Shape must be at
// most Span bytes long, so a match split across two pieces of a big file is still seen.
type Finder struct {
	Exact []string
	Shape *regexp.Regexp
	Span  int
}

// In reports whether b holds what f looks for.
func (f Finder) In(b []byte) bool {
	for _, e := range f.Exact {
		if e != "" && bytes.Contains(b, []byte(e)) {
			return true
		}
	}
	return f.Shape != nil && f.Shape.Match(b)
}

// span is the longest text f must see whole.
func (f Finder) span() int {
	n := 0
	if f.Shape != nil {
		n = f.Span
	}
	for _, e := range f.Exact {
		n = max(n, len(e))
	}
	return n
}

// Holds reports whether what find looks for is written anywhere in what the commits base..head of the clean copy would add to
// the remote: every commit on the way (so a file added and removed again counts), its message, its file and folder names and its
// files. It finds the text as written only; a secret that was hidden or encoded is not found.
func Holds(ctx context.Context, clean, base, head string, find Finder) (bool, error) {
	if find.span() == 0 || (find.Shape != nil && find.Span <= 0) {
		return false, errors.New("work: nothing to look for")
	}
	list, err := cloneGit(ctx, clean, "rev-list", "--objects", "--no-object-names", base+".."+head, "--")
	if err != nil {
		return false, err
	}
	if list == "" {
		return false, nil
	}
	cmd := cloneCmd(ctx, clean, "cat-file", "--batch")
	cmd.Stdin = strings.NewReader(list + "\n")
	out, err := cmd.StdoutPipe()
	if err != nil {
		return false, err
	}
	if err := cmd.Start(); err != nil {
		return false, err
	}
	found, rerr := scanBatch(bufio.NewReader(out), strings.Count(list, "\n")+1, find)
	_, _ = io.Copy(io.Discard, out)
	if err := cmd.Wait(); err != nil {
		return false, fmt.Errorf("git cat-file: %w", err)
	}
	return found, rerr
}

// scanBatch reads n objects as git cat-file --batch writes them and looks in each for what find looks for, a piece at a time.
func scanBatch(r *bufio.Reader, n int, find Finder) (bool, error) {
	found := false
	span := find.span()
	buf := make([]byte, 64<<10+span)
	for range n {
		header, err := r.ReadString('\n')
		if err != nil {
			return false, fmt.Errorf("git cat-file ended early: %w", err)
		}
		f := strings.Fields(header)
		if len(f) != 3 {
			return false, fmt.Errorf("git cat-file said %q", strings.TrimSpace(header))
		}
		size, err := strconv.ParseInt(f[2], 10, 64)
		if err != nil {
			return false, err
		}
		kept := 0 // the end of the last piece, so a secret across two pieces is seen
		for size > 0 {
			k := int(min(size, 64<<10))
			if _, err := io.ReadFull(r, buf[kept:kept+k]); err != nil {
				return false, fmt.Errorf("git cat-file ended early: %w", err)
			}
			size -= int64(k)
			have := kept + k
			if find.In(buf[:have]) {
				found = true
			}
			kept = min(have, span-1)
			copy(buf, buf[have-kept:have])
		}
		if _, err := r.Discard(1); err != nil { // the newline after the object
			return false, err
		}
	}
	return found, nil
}
