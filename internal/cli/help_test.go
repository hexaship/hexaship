package cli

import (
	"context"
	"flag"
	"maps"
	"slices"
	"strings"
	"testing"
)

// #95: a command is in exactly one group of the global help, or is a hidden alias. A new one cannot be left out: Run refuses
// a command with no help, and this refuses help that is not listed.
func TestEveryCommandIsListedOnce(t *testing.T) {
	listed := map[string]int{}
	for _, g := range groups {
		for _, n := range g.names {
			listed[n]++
			if helps[n].short == "" || helps[n].full == "" {
				t.Errorf("%s is listed with no help", n)
			}
		}
	}
	for _, n := range hidden {
		listed[n]++
	}
	all := slices.Concat(slices.Collect(maps.Keys(commands)), slices.Collect(maps.Keys(helps)))
	for _, n := range all {
		if listed[n] != 1 {
			t.Errorf("%q is in %d groups or hidden lists of help.go, want one", n, listed[n])
		}
	}
	for n := range listed {
		if helps[n].full == "" && n != "run-check" {
			t.Errorf("%q has no --help", n)
		}
	}
}

// Every flag that does something, on every command, is in its --help. --json is in the global help.
func TestHelpNamesEveryFlag(t *testing.T) {
	names := slices.Concat(slices.Collect(maps.Keys(commands)), slices.Collect(maps.Keys(helps)))
	flags := map[string]int{}
	for _, name := range names {
		fs := flag.NewFlagSet(name, flag.ContinueOnError)
		if (&App{}).define(context.Background(), name, fs, new(bool)) == nil {
			if name != "version" && name != "help" {
				t.Errorf("%s has help and no command", name)
			}
			continue
		}
		fs.VisitAll(func(f *flag.Flag) {
			flags[name]++
			if f.Usage != noEffect && !strings.Contains(helps[name].full, "--"+f.Name) {
				t.Errorf("%s --help does not say --%s", name, f.Name)
			}
		})
	}
	for _, name := range []string{"build", "init", "doctor", "stop", "approve", "plan"} {
		if flags[name] == 0 {
			t.Errorf("%s: its flags were not looked at", name)
		}
	}
}

// Help says issue, and ends with one or two examples.
func TestHelpWordsAndExamples(t *testing.T) {
	for name, h := range helps {
		if strings.Contains(strings.ToLower(strings.ReplaceAll(h.short+h.full, "--ticket", "")), "ticket") { // the flag's name may
			t.Errorf("%s: say issue", name)
		}
		_, examples, ok := strings.Cut(h.full, "\nExample")
		lines := strings.Split(strings.TrimSpace(examples), "\n")
		if !ok || len(lines) < 2 || len(lines) > 3 { // the heading's rest, then one or two
			t.Errorf("%s: want one or two examples, got %q", name, examples)
			continue
		}
		for _, l := range lines[1:] {
			if !strings.HasPrefix(l, "  ") || !strings.Contains(l, "hexaship ") {
				t.Errorf("%s: not an example: %q", name, l)
			}
		}
		for _, l := range strings.Split(h.full, "\n") {
			if len(l) > 120 {
				t.Errorf("%s: a line of %d: %q", name, len(l), l)
			}
		}
	}
}
