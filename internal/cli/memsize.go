package cli

// The memory of the box that builds and tests a repo: what doctor and init show, and the setting that overrides it. The
// number itself comes from package boxsize.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/hexaship/hexaship/internal/box"
	"github.com/hexaship/hexaship/internal/boxsize"
	"github.com/hexaship/hexaship/internal/check"
	"github.com/hexaship/hexaship/internal/core"
)

// checkMemory is the limit of the build and test box for the repo, and where the number came from, worked out from a plain
// copy of its default branch. "" when there is no repo or the branch cannot be read.
func (a *App) checkMemory(ctx context.Context, r repoChecks) string {
	if r.remote == "" || a.Eng == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, checkLimit)
	defer cancel()
	work := filepath.Join(core.Home(), "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		return ""
	}
	var b [6]byte
	rand.Read(b[:])
	dir := filepath.Join(work, "size-"+hex.EncodeToString(b[:]))
	defer os.RemoveAll(dir)
	if _, err := a.Eng.Work.Export(ctx, r.top, r.base, dir); err != nil {
		return ""
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return ""
	}
	defer root.Close()
	return boxsize.Line(check.ReadNeeds(root.FS()).BoxMemory, core.ReadSettings().Check.MemoryMB, box.FreeMemoryMB(ctx))
}

// memorySetting shows or changes check.memory_mb.
func (a *App) memorySetting(jsonOut bool) (int, error) {
	const how = "Write: hexaship settings " + boxsize.Setting + " [<MB>|auto]."
	switch len(a.pos) {
	case 0:
		mb := core.ReadSettings().Check.MemoryMB
		if jsonOut {
			a.printJSON(map[string]any{"check": map[string]any{"memory_mb": mb}})
			return 0, nil
		}
		if mb == 0 {
			fmt.Fprintln(a.Out, "Memory for build and tests is worked out from each repo (`hexaship doctor` shows the number).")
			return 0, nil
		}
		fmt.Fprintf(a.Out, "Memory for build and tests is %d MB for every repo. To work it out from each repo again: hexaship settings %s auto.\n", mb, boxsize.Setting)
		return 0, nil
	case 1:
	default:
		return 2, usageError(how)
	}
	mb, err := strconv.Atoi(a.pos[0])
	if a.pos[0] == "auto" {
		mb, err = 0, nil
	}
	if err != nil {
		return 2, usageError(how)
	}
	if err := core.SaveSettings(map[string]int{boxsize.Setting: mb}, nil); err != nil {
		return 1, fmt.Errorf("Not saved: %v.", err)
	}
	msg := fmt.Sprintf("Saved: build and tests get %d MB for every repo, from their next run.", mb)
	if mb == 0 {
		msg = "Saved: the memory for build and tests is worked out from each repo again."
	}
	return a.done(jsonOut, "", msg, "hexaship doctor")
}
