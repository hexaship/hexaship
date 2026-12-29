package cli

import (
	"os"
	"testing"
)

// The width comes from the terminal under the writers that scrub what is printed, not from $COLUMNS, which shells do not export.
func TestColumnsAreReadFromTheTerminalUnderTheWrappers(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "tty")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	old := winCols
	t.Cleanup(func() { winCols = old })
	winCols = func(g *os.File) int {
		if g == f {
			return 45
		}
		return 0
	}
	t.Setenv("COLUMNS", "")
	a := &App{Out: &scrubbed{plainWriter{w: f}}}
	if got := unwrapRaw(a.Out); got != f {
		t.Fatalf("unwrapped to %T", got)
	}
	if n := a.columns(unwrapRaw(a.Out)); n != 45 {
		t.Fatalf("columns = %d, want 45 from the terminal", n)
	}
}
