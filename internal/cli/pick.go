package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// option is one line of a picker. key is a word that also picks it when typed.
type option struct {
	key, text string
}

// pick asks the person to choose one of opts and returns its index. At a terminal it is a list moved with the arrow keys (or
// j and k, or a number) and taken with Enter; elsewhere the list is numbered and a number, a key or Enter for def is read.
func (a *App) pick(ctx context.Context, question string, opts []option, def int) (int, error) {
	if f, ok := a.In.(*os.File); ok && a.atTerminal() && isTerminal(f) {
		if i, err := a.pickKeys(ctx, f, question, opts, def); !errors.Is(err, errNoKeys) {
			return i, err
		}
	}
	fmt.Fprintln(a.Err, question)
	for i, o := range opts {
		fmt.Fprintf(a.Err, "  %d. %s\n", i+1, o.text)
	}
	for range 3 {
		answer, err := a.ask(ctx, fmt.Sprintf("Type a number or press Enter for %d: ", def+1))
		if err != nil {
			return 0, err
		}
		if i, ok := pickAnswer(strings.ToLower(strings.TrimSpace(answer)), opts, def); ok {
			return i, nil
		}
		a.marked(amber, fmt.Sprintf("Type a number from 1 to %d, or press Enter for %d.", len(opts), def+1))
	}
	return 0, errors.New("Nothing was chosen.")
}

// pickAnswer reads a typed answer: empty is def, else a number from 1 or an option's key.
func pickAnswer(answer string, opts []option, def int) (int, bool) {
	if answer == "" {
		return def, true
	}
	if n, err := strconv.Atoi(answer); err == nil && n >= 1 && n <= len(opts) {
		return n - 1, true
	}
	for i, o := range opts {
		if o.key != "" && o.key == answer {
			return i, true
		}
	}
	return 0, false
}

var errNoKeys = errors.New("the terminal cannot hand over single keys")

// pickKeys draws the list and moves the marker with the keys until Enter.
func (a *App) pickKeys(ctx context.Context, f *os.File, question string, opts []option, at int) (int, error) {
	restore, err := hideInput(f)
	if err != nil {
		return 0, errNoKeys
	}
	defer restore()
	fmt.Fprintln(a.Err, question+"  (arrow keys, then Enter)")
	draw := func(first bool) {
		if !first {
			fmt.Fprintf(a.Err, "\x1b[%dA", len(opts))
		}
		for i, o := range opts {
			mark := "  "
			if i == at {
				mark = "> "
			}
			fmt.Fprintf(a.Err, "\r\x1b[2K%s%s\n", mark, o.text)
		}
	}
	draw(true)
	for {
		b, err := readKey(ctx, f)
		if err != nil {
			if ctx.Err() != nil {
				return 0, ctx.Err()
			}
			return 0, errStopped
		}
		switch s := string(b); {
		case s == "\x1b[A" || s == "\x1bOA" || s == "k":
			at = (at + len(opts) - 1) % len(opts)
		case s == "\x1b[B" || s == "\x1bOB" || s == "j" || s == "\t":
			at = (at + 1) % len(opts)
		case s == "\n" || s == "\r":
			return at, nil
		case s == "\x04" || s == "q" || s == "\x1b": // Ctrl-D, q or Esc: nothing chosen
			return 0, errStopped
		case len(s) == 1 && s[0] >= '1' && s[0] <= '9' && int(s[0]-'1') < len(opts):
			at = int(s[0] - '1')
		default:
			continue
		}
		draw(false)
	}
}
