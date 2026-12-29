package incoming

import (
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// What CI never proves (Omvana, 28-12): a change of base image or runtime version passes the checks, because the checks run
// on the runtime the CI machine has and never build the image; the first build of it is then the production deploy. The
// check box does not build it either, so the receipt says so, and only the person decides.

// runtimeChange is one file whose change moves the base image or runtime version, in a few words: "node:22 to node:26".
type runtimeChange struct{ file, what string }

var (
	fromLine  = regexp.MustCompile(`(?i)^\s*FROM\s+(?:--platform=\S+\s+)?(\S+)`)
	stageName = regexp.MustCompile(`(?i)^\s*FROM\s+.*\s+AS\s+(\S+)\s*$`)
	// An ARG that a FROM line may read: FROM node:${NODE_VERSION} moves when only the ARG does.
	argLine     = regexp.MustCompile(`(?i)^\s*ARG\s+(\w*(?:VERSION|IMAGE|TAG|BASE)\w*)=(\S+)`)
	composeLine = regexp.MustCompile(`^\s*image:\s*["']?([^"'\s#]+)`)
	goLine      = regexp.MustCompile(`^\s*(go|toolchain)\s+(\S+)`)
	// package.json: packageManager is a key of its own; "node" is the engines (or volta) key, and only node: a "pnpm" or
	// "yarn" key is also a dependency name, and a dependency bump is not a runtime move.
	engineLine  = regexp.MustCompile(`^\s*"(packageManager|node)"\s*:\s*"([^"]+)"`)
	enginesOne  = regexp.MustCompile(`"engines"\s*:\s*\{[^}]*"node"\s*:\s*"([^"]+)"`)
	digest      = regexp.MustCompile(`@sha256:([0-9a-f]{12})[0-9a-f]+`)
	versionFile = []string{".nvmrc", ".node-version", ".python-version", ".ruby-version", ".java-version", ".tool-versions", ".sdkmanrc",
		"runtime.txt", "rust-toolchain", "rust-toolchain.toml", ".bun-version", ".terraform-version"}
	// A workflow step that builds a container image, as far as these words go.
	buildsImage = regexp.MustCompile(`(?i)docker(?:\s+buildx)?\s+build\b|docker/build-push-action|docker/bake-action|depot/build-push-action|\bbuildah\s+(?:bud|build)\b|podman\s+build\b|kaniko|docker\s+compose\s+build|docker-compose\s+build|\bpack\s+build\b|\bko\s+build\b|gcloud\s+builds\s+submit`)
)

// composeFile says whether a file is a Compose file, whose image: lines name base images too.
func composeFile(name string) bool {
	b := strings.ToLower(path.Base(name))
	return (strings.HasPrefix(b, "docker-compose") || strings.HasPrefix(b, "compose")) && (strings.HasSuffix(b, ".yml") || strings.HasSuffix(b, ".yaml"))
}

// runtimeFile says whether a file can move the base image or the runtime version.
func runtimeFile(name string) bool {
	b := strings.ToLower(path.Base(name))
	return imageFile(name) || composeFile(name) || b == "go.mod" || b == "package.json" || slices.Contains(versionFile, b)
}

// stages names the build stages of a Dockerfile in the version (FROM x AS name), which a later FROM may start from.
func stages(src, file string) []string {
	var out []string
	for _, l := range strings.Split(string(readCapped(filepath.Join(src, filepath.FromSlash(file)))), "\n") {
		if m := stageName.FindStringSubmatch(l); m != nil {
			out = append(out, strings.ToLower(m[1]))
		}
	}
	return out
}

// fromArgs names the build arguments a FROM line of the version's Dockerfile reads (FROM node:${NODE_VERSION}).
func fromArgs(src, file string) []string {
	var out []string
	for _, l := range strings.Split(string(readCapped(filepath.Join(src, filepath.FromSlash(file)))), "\n") {
		if m := fromLine.FindStringSubmatch(l); m != nil {
			for _, a := range argRef.FindAllStringSubmatch(m[1], -1) {
				out = append(out, strings.ToUpper(a[1]+a[2]))
			}
		}
	}
	return out
}

var argRef = regexp.MustCompile(`\$\{(\w+)[^}]*\}|\$(\w+)`)

// readCapped reads at most 1 MiB of a regular file of the version; anything else reads as empty.
func readCapped(p string) []byte {
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return nil
	}
	f, err := os.Open(p)
	if err != nil {
		return nil
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, 1<<20))
	return b
}

// imageFile says whether a file is a container build file.
func imageFile(name string) bool {
	b := strings.ToLower(path.Base(name))
	return strings.HasPrefix(b, "dockerfile") || strings.HasPrefix(b, "containerfile") || strings.HasSuffix(b, ".dockerfile")
}

// runtimeChanges reads a unified diff and returns the base images and runtime versions it moves, one line per file. src is
// the version's files, for the stage names of a Dockerfile.
func runtimeChanges(patch []byte, src string) []runtimeChange {
	type side struct{ old, new []string }
	byFile := map[string]*side{}
	var order []string
	file, header := "", false
	for _, l := range strings.Split(string(patch), "\n") {
		switch {
		case strings.HasPrefix(l, "diff --git "):
			file, header = "", true
		case header && strings.HasPrefix(l, "@@"):
			header = false
		case header && strings.HasPrefix(l, "+++ "):
			file = strings.TrimPrefix(strings.TrimSpace(strings.TrimPrefix(l, "+++ ")), "b/") // a removed file is /dev/null
			if !runtimeFile(file) {
				file = ""
			}
		case header, file == "":
		case strings.HasPrefix(l, "+"), strings.HasPrefix(l, "-"):
			b := strings.ToLower(path.Base(file))
			var key string
			switch {
			case imageFile(file):
				if m := fromLine.FindStringSubmatch(l[1:]); m != nil {
					if img := strings.ToLower(m[1]); img != "scratch" && !slices.Contains(stages(src, file), img) {
						key = m[1]
					}
				} else if m := argLine.FindStringSubmatch(l[1:]); m != nil && slices.Contains(fromArgs(src, file), strings.ToUpper(m[1])) {
					key = m[1] + "=" + m[2] // only an ARG a FROM reads: APP_VERSION=1.4.2 is a release, not a base image
				}
			case composeFile(file):
				if m := composeLine.FindStringSubmatch(l[1:]); m != nil {
					key = m[1]
				}
			case b == "go.mod":
				if m := goLine.FindStringSubmatch(l[1:]); m != nil {
					key = m[1] + " " + m[2]
				}
			case b == "package.json":
				if m := engineLine.FindStringSubmatch(l[1:]); m != nil {
					key = m[1] + " " + m[2]
				} else if m := enginesOne.FindStringSubmatch(l[1:]); m != nil {
					key = "node " + m[1]
				}
			case slices.Contains(versionFile, b):
				key = strings.TrimSpace(l[1:])
			}
			if key == "" || strings.HasPrefix(key, "#") {
				continue
			}
			key = digest.ReplaceAllString(key, "@sha256:${1}…")
			s := byFile[file]
			if s == nil {
				s = &side{}
				byFile[file] = s
				order = append(order, file)
			}
			if l[0] == '+' {
				s.new = append(s.new, key)
			} else {
				s.old = append(s.old, key)
			}
		}
	}
	var out []runtimeChange
	for _, f := range order {
		s := byFile[f]
		var gone, came []string
		for _, o := range s.old {
			if !slices.Contains(s.new, o) && !slices.Contains(gone, o) {
				gone = append(gone, o)
			}
		}
		for _, n := range s.new {
			if !slices.Contains(s.old, n) && !slices.Contains(came, n) {
				came = append(came, n)
			}
		}
		switch {
		case len(came) == 0:
			continue // only lines that came back as they were, or a removal
		case len(gone) == 0:
			out = append(out, runtimeChange{f, strings.Join(came, ", ")})
		default:
			out = append(out, runtimeChange{f, strings.Join(gone, ", ") + " to " + strings.Join(came, ", ")})
		}
	}
	return out
}

// imageWorkflows names the workflow files, in the version's own files under src, that build a container image.
func imageWorkflows(src string) []string {
	var out []string
	for _, pat := range []string{"*.yml", "*.yaml"} {
		fs, _ := filepath.Glob(filepath.Join(src, ".github", "workflows", pat))
		for _, f := range fs {
			if buildsImage.Match(readCapped(f)) {
				out = append(out, filepath.Base(f))
			}
		}
	}
	slices.Sort(out)
	return out
}

// runtimeLines says, for each base image or runtime the change moves, that no check built it before deploy. They are
// NOT TESTED lines: the box ran the build command on its own image, and a workflow that builds images is named, never
// taken to have built this one. cut says the patch was not read in full.
func runtimeLines(patch []byte, files []string, src string, cut bool) []string {
	var lines []string
	changes := runtimeChanges(patch, src)
	ci := "Hexaship found no workflow step on this branch that builds an image, so the first build of it may be the deploy"
	if ws := imageWorkflows(src); len(ws) > 0 {
		ci = "a workflow seems to build images (" + strings.Join(ws, ", ") + "); see that it built this one before you deploy"
	}
	for _, c := range changes {
		what, box := "the runtime version", "Hexaship's box did not set up that runtime; it used its own"
		if imageFile(c.file) || composeFile(c.file) {
			what, box = "the base image", "Hexaship's box does not build that image"
		}
		lines = append(lines, notTested+what+" this change moves ("+c.file+": "+c.what+"): "+box+", and "+ci)
	}
	if cut {
		for _, f := range files {
			if runtimeFile(f) && !slices.ContainsFunc(changes, func(c runtimeChange) bool { return c.file == f }) {
				lines = append(lines, notTested+"whether "+f+" moves the base image or runtime: the change is too big to read in full")
			}
		}
	}
	return lines
}
