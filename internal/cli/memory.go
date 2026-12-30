package cli

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/hexaship/hexaship/internal/core"
	"github.com/hexaship/hexaship/internal/memory"
)

func init() {
	register("memory", command{setup: func(fs *flag.FlagSet) func(context.Context, *App, bool) (int, error) {
		all := fs.Bool("all", false, "")
		person := fs.Bool("person", false, "")
		return func(ctx context.Context, a *App, jsonOut bool) (int, error) {
			return a.memory(ctx, jsonOut, *all, *person)
		}
	}})
}

const memoryHow = "Write: hexaship memory, hexaship memory on|off [--all], hexaship memory where home|repo [--all], or hexaship memory path [--person]."

// notesHere is where the notes of the repo in this folder are; remote is "" outside a repo with a GitHub origin.
func (a *App) notesHere(ctx context.Context) (memory.Place, string) {
	top, remote, ok := originOf(ctx, a.Cwd)
	if !ok {
		top, remote = "", ""
	}
	return memory.Locate(core.ReadSettings().Memory, remote, top), remote
}

func (a *App) memory(ctx context.Context, jsonOut, all, person bool) (int, error) {
	p, remote := a.notesHere(ctx)
	scope := func() (string, error) {
		if all {
			return "", nil
		}
		if remote == "" {
			return "", usageError("This folder is not a repo with a GitHub origin. Add --all to change it for every repo.")
		}
		return remote, nil
	}
	switch {
	case len(a.pos) == 0:
		return a.showNotes(jsonOut, p, remote)
	case len(a.pos) == 1 && (a.pos[0] == "on" || a.pos[0] == "off"):
		r, err := scope()
		if err != nil {
			return 2, err
		}
		on := a.pos[0] == "on"
		if err := core.SaveMemory(r, &on, ""); err != nil {
			return 1, fmt.Errorf("Not saved: %w.", err)
		}
		what := "for " + r
		if r == "" {
			what = "for every repo without a setting of its own"
		}
		msg := "Notes are kept " + what + ": Hexaship's agents read them before each job."
		if !on {
			msg = "Notes are off " + what + ": nothing is read or written. The files stay."
		}
		return a.done(jsonOut, "", msg, "hexaship memory")
	case len(a.pos) == 2 && a.pos[0] == "where" && (a.pos[1] == core.MemoryHome || a.pos[1] == core.MemoryInRepo):
		r, err := scope()
		if err != nil {
			return 2, err
		}
		if err := core.SaveMemory(r, nil, a.pos[1]); err != nil {
			return 1, fmt.Errorf("Not saved: %w.", err)
		}
		msg := "New notes go in Hexaship's folder (~/.hexaship/memory). Notes already kept elsewhere stay there; move them by hand."
		if a.pos[1] == core.MemoryInRepo {
			msg = "New notes go in the repo, in .hexaship/memory, kept out of git until you remove the .gitignore there. Notes already kept elsewhere stay there; move them by hand."
		}
		return a.done(jsonOut, "", msg, "hexaship memory")
	case len(a.pos) == 1 && a.pos[0] == "path":
		path := p.Person
		if !person {
			if p.Project == "" {
				return 2, usageError("This folder is not a repo with a GitHub origin. Add --person for your own notes.")
			}
			path = p.Project
		}
		if jsonOut {
			a.printJSON(map[string]any{"path": path})
			return 0, nil
		}
		fmt.Fprintln(a.Out, path)
		return 0, nil
	}
	return 2, usageError(memoryHow)
}

// noteView is one notes file as `memory` and the dashboard show it.
type noteView struct {
	Path    string `json:"path"`
	Text    string `json:"text"`
	Bytes   int    `json:"bytes"`
	Cap     int    `json:"cap"`
	Problem string `json:"problem"`
}

func viewNotes(p memory.Place, path string) noteView {
	v := noteView{Path: path, Cap: memory.MostKept}
	if path == "" {
		return v
	}
	text, err := memory.Read(p, path)
	switch {
	case err != nil:
		v.Problem = err.Error()
	default:
		v.Text, v.Bytes = text, len(text)
		if n, found := memory.Secret(text); found {
			v.Problem = fmt.Sprintf("line %d looks like it holds a password, token or key, so no agent is given these notes; remove it", n)
		}
	}
	return v
}

func (a *App) showNotes(jsonOut bool, p memory.Place, remote string) (int, error) {
	project, person := viewNotes(p, p.Project), viewNotes(p, p.Person)
	s := core.ReadSettings().Memory
	gOn, gWhere := s.For("")
	if jsonOut {
		a.printJSON(map[string]any{"repo": remote, "on": p.On, "where": p.Where, "global": map[string]any{"on": gOn, "where": gWhere},
			"project": project, "person": person})
		return 0, nil
	}
	state := "on"
	if !p.On {
		state = "off"
	}
	if remote == "" {
		fmt.Fprintf(a.Out, "Notes are %s for repos without a setting of their own. This folder is not a repo with a GitHub origin.\n", state)
	} else {
		fmt.Fprintf(a.Out, "Notes for %s are %s, kept in %s.\n", remote, state, map[string]string{core.MemoryHome: "Hexaship's folder", core.MemoryInRepo: "the repo"}[p.Where])
	}
	for _, v := range []struct {
		name string
		v    noteView
	}{{"This project", project}, {"About you", person}} {
		if v.v.Path == "" {
			continue
		}
		fmt.Fprintf(a.Out, "\n%s: %s\n", v.name, v.v.Path)
		switch {
		case v.v.Problem != "":
			fmt.Fprintln(a.Out, "  Not used: "+v.v.Problem+".")
		case strings.TrimSpace(v.v.Text) == "":
			fmt.Fprintln(a.Out, "  Nothing yet.")
		default:
			for _, l := range strings.Split(strings.TrimRight(v.v.Text, "\n"), "\n") {
				fmt.Fprintln(a.Out, "  "+l)
			}
		}
	}
	fmt.Fprintln(a.Out, "\nEdit the files as you like; never put a password or key in them. Next: hexaship memory off, to stop keeping notes here.")
	return 0, nil
}
