package gittest_test

import "github.com/hexaship/hexaship/internal/gittest"

// Tests must never touch the repository they are run from (see gittest.Isolate).
func init() { gittest.Isolate() }
