package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/hexaship/hexaship/internal/mcp"
)

// callLimit is how long one command run for another surface may take. build returns as soon as the job is started, so this is
// generous.
const callLimit = 10 * time.Minute

// repoCallLimit is for `doctor --repo`, which runs the repo's tests and then an agent before it answers.
const repoCallLimit = 30 * time.Minute

// childRunner runs this same program as a separate command, with no terminal, so whoever asks through it (mcp, dashboard) is
// held to every rule the command line holds an agent to. Tests replace it with App.MCPRun.
func (a *App) childRunner() (mcp.Runner, error) {
	if a.MCPRun != nil {
		return a.MCPRun, nil
	}
	self, err := os.Executable()
	if err != nil {
		return nil, errors.New("cannot find the hexaship program to run the tools: " + err.Error())
	}
	return func(ctx context.Context, args []string) (string, int, error) {
		limit := callLimit
		if len(args) > 0 && args[0] == "doctor" && slices.Contains(args, "--repo") {
			limit = repoCallLimit
		}
		ctx, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		cmd := exec.CommandContext(ctx, self, args...)
		cmd.Dir, cmd.Env = a.Cwd, a.Env
		stopGently(cmd)
		cmd.WaitDelay = 30 * time.Second // then it is killed, and a child left holding the pipe cannot hang the call
		var out bytes.Buffer
		errOut := &tail{max: 600}
		cmd.Stdout, cmd.Stderr = &out, errOut // stdin stays empty: never a terminal, so approving needs the person's words
		err := cmd.Run()
		if ctx.Err() != nil {
			return "", 1, fmt.Errorf("%w (%s)", mcp.ErrUnknown, ctx.Err())
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			if strings.TrimSpace(out.String()) == "" && errOut.String() != "" {
				b, _ := json.Marshal(map[string]any{"error": "hexaship stopped without an answer: " + errOut.String()})
				return string(b), exit.ExitCode(), nil
			}
			return out.String(), exit.ExitCode(), nil
		}
		if err != nil {
			return "", 1, err
		}
		return out.String(), 0, nil
	}, nil
}

// tail keeps the last max bytes written to it.
type tail struct {
	max int
	b   []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = t.b[len(t.b)-t.max:]
	}
	return len(p), nil
}

func (t *tail) String() string { return strings.TrimSpace(string(t.b)) }
