package memory

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The notes are anyone's words who can merge to a repo, and hold lines from earlier jobs. No code that decides may read them:
// only these files take the notes in, and of those only helpers defined in the engine's own memory.go write notes. The rest
// pass Job.Memory into a prompt. One of those prompts is the reviewer's, whose answer the gate acts on: the engine gives the
// gate only what a person wrote (memory.ReviewPrompt), which the gate's and engine's tests hold.
var (
	mayImport = []string{"internal/engine/memory.go", "internal/cli/memory.go", "internal/cli/dashboard_memory.go"}
	mayRead   = []string{"internal/engine/engine.go", "internal/engine/memory.go", "internal/gate/agents.go", "internal/plan/plan.go", "internal/core/core.go", "internal/core/settings.go"}
)

func TestNotesOnlyEverGoIntoPrompts(t *testing.T) {
	root, _ := filepath.Abs("../..")
	fset := token.NewFileSet()
	err := filepath.WalkDir(filepath.Join(root, "internal"), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if strings.HasPrefix(rel, "internal/memory/") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		for _, im := range f.Imports {
			if strings.Trim(im.Path.Value, `"`) == "github.com/hexaship/hexaship/internal/memory" && !slices.Contains(mayImport, rel) {
				t.Errorf("%s imports package memory", rel)
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			// In the gate, the notes go into the review prompt and nowhere else: notes() is called only in agents.go.
			if c, ok := n.(*ast.CallExpr); ok && strings.HasPrefix(rel, "internal/gate/") && rel != "internal/gate/agents.go" {
				if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "notes" {
					t.Errorf("%s calls notes() (%s)", rel, fset.Position(c.Pos()))
				}
			}
			if s, ok := n.(*ast.SelectorExpr); ok && s.Sel.Name == "Memory" && !slices.Contains(mayRead, rel) {
				// core.Settings.Memory (where the notes are) is read by the files that may import this package.
				if !slices.Contains(mayImport, rel) {
					t.Errorf("%s reads .Memory (%s)", rel, fset.Position(s.Pos()))
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
