package work

import (
	"bufio"
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// A shaped secret split across two pieces of a big object is still found, and nothing is found where there is none.
func TestScanBatchFindsAShapeAcrossPieces(t *testing.T) {
	shape := regexp.MustCompile(`key-[a-z]{20}`)
	find := Finder{Shape: shape, Span: 24}
	key := "key-" + strings.Repeat("q", 20)
	for _, at := range []int{0, 64<<10 - 10, 64<<10 - 1, 64 << 10, 3 << 16} {
		body := strings.Repeat("x", at) + key + strings.Repeat("y", 50)
		batch := fmt.Sprintf("aa blob %d\n%s\nbb blob 3\nzzz\n", len(body), body)
		found, err := scanBatch(bufio.NewReader(strings.NewReader(batch)), 2, find)
		if err != nil || !found {
			t.Errorf("at %d: found %v, %v", at, found, err)
		}
	}
	body := strings.Repeat("x", 70<<10) + "key-short"
	batch := fmt.Sprintf("aa blob %d\n%s\n", len(body), body)
	if found, err := scanBatch(bufio.NewReader(strings.NewReader(batch)), 1, find); err != nil || found {
		t.Errorf("found %v, %v", found, err)
	}
}

// An empty finder is refused rather than finding nothing.
func TestHoldsNeedsSomethingToLookFor(t *testing.T) {
	if _, err := Holds(t.Context(), t.TempDir(), "a", "b", Finder{Exact: []string{""}}); err == nil {
		t.Fatal("no error")
	}
}
