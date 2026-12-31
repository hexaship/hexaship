package box

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math/big"
	"strconv"
	"time"
)

// On macOS the boxes run in the podman machine VM, and a unix socket made on the Mac cannot be opened from inside it, so the
// proxy listens on the Mac's loopback instead, and a small relay container carries the box to it. The box has no network at
// all, as on Linux (--network none: no card but lo, no route, no gateway). The relay (our image, socat, on Podman's ordinary
// network) listens on a unix socket in a named volume made for this one run; the box mounts that volume where Linux mounts
// its proxy socket, so inside the box everything is as on Linux: socat on 127.0.0.1:3128 to /run/hxproxy/p.sock. The
// relay forwards that socket to the proxy, as host.containers.internal. A named volume lives on the VM's own disk, not on
// the folders it shares with the Mac, so a unix socket works there. So the proxy is still the only way out, and the list of
// what it allows stays outside every box. An internal network was tried first: a box can still connect to its own network's
// gateway address, which is the VM's, so there is no network.
//
// The relay and the box run as the same user (--userns=keep-id): the volume is made over to the first container that mounts
// it, and the socket, mode 0600, is the person's own.
//
// Other programs on the Mac can connect to the proxy's port too. It gives them nothing but package downloads and the listed
// hosts; the model relay answers only a call that carries the stand-in login made at random for one run (relay.Relay.Key).

const (
	wayHost    = "host.containers.internal" // the Mac, as a container with a way out sees it
	wayDir     = "/run/hxproxy"             // where the volume is mounted, in the relay and in the box: as on Linux
	wayStreams = 256                        // connections the relay carries at once
	wayMemory  = "512m"                     // what 256 streams with their socket buffers need
)

// wayWait is how long the relay has to make its socket. Only tests change it.
var wayWait = 10 * time.Second

// macListen is where the proxy listens for the relay on macOS. Only tests change it: on Linux, which they run on, a
// container reaches the computer by another address than loopback, so in darwin mode there (HEXASHIP_TEST_GOOS) the proxy
// listens on every address while the test runs (docs/macos.md).
var macListen = "127.0.0.1:0"

// startWay makes the volume and the relay one box needs to reach the proxy listening on the Mac's port, and waits until the
// relay has made its socket. It returns the volume the box mounts at wayDir, the SELinux level the box must be made with,
// and what removes the relay and then the volume. A relay that does not come up is a box that was not made.
//
// The podman machine's system (Fedora CoreOS) runs SELinux, which gives each container its own random categories, and a
// socket made by the relay carries the relay's: a box with other ones is refused when it connects. So the relay and the box
// of one run are given the same random level, which podman ignores where there is no SELinux.
//
// Never put /run/hxproxy in the image: podman would copy its owner onto the volume, and the person's user could not make
// the socket in it.
func startWay(ctx context.Context, box string, port int, life time.Duration) (volume, level string, remove func(), err error) {
	volume, relay := box+"-way", box+"-way"
	seccomp, err := assetPath("seccomp.json", seccompJSON)
	if err != nil {
		return "", "", nil, err
	}
	level, err = mcsLevel()
	if err != nil {
		return "", "", nil, err
	}
	deadline := time.Now().Add(createLimit + life + sweepGrace + time.Minute).Unix()
	labels := []string{"--label", LabelBox + "=1", "--label", LabelDeadline + "=" + strconv.FormatInt(deadline, 10),
		"--label", LabelOwner + "=" + ownerID()}
	remove = func() {
		removeContainer(relay)
		removeVolume(volume)
	}
	fail := func(err error) (string, string, func(), error) {
		remove()
		if ctx.Err() != nil {
			return "", "", nil, ctx.Err()
		}
		return "", "", nil, err
	}
	if out, err := podman(ctx, append(append([]string{"volume", "create"}, labels...), volume)...); err != nil {
		return fail(&NotMade{Step: "volume create", Said: out})
	}
	// Always our image, never the box's: that one may come from the repo.
	args := append([]string{"run", "--detach", "--init", "--pull=never", "--name", relay, userNS, "--http-proxy=false",
		"--cap-drop=ALL", "--security-opt=no-new-privileges", "--security-opt", "seccomp=" + seccomp, "--read-only",
		"--security-opt", "label=level:" + level,
		"--mount", "type=volume,source=" + volume + ",destination=" + wayDir,
		"--memory", wayMemory, "--memory-swap", wayMemory, "--pids-limit", "512", "--log-driver", "k8s-file", "--log-opt", "max-size=1m",
		"--timeout", strconv.Itoa(int((createLimit + life).Seconds() + 0.999))}, labels...)
	// -d -d -d: a refused connection to the proxy, and each retry, shows in the relay's log (a single -d does not show a retry). Under load a connect to the Mac can
	// be refused for a moment, and the box would see only a connection closed without a word.
	args = append(args, DefaultImage, "socat", "-d", "-d", "-d",
		"UNIX-LISTEN:"+wayDir+"/p.sock,fork,mode=600,max-children="+strconv.Itoa(wayStreams),
		"TCP:"+wayHost+":"+strconv.Itoa(port)+",retry=20,interval=0.1")
	if out, err := podman(ctx, args...); err != nil {
		return fail(&NotMade{Step: "relay", Said: out})
	}
	// A relay that died, or has no socket yet, would only show as a box whose downloads fail, and the change would be blamed.
	for until := time.Now().Add(wayWait); ; time.Sleep(100 * time.Millisecond) {
		out, err := podman(ctx, "exec", relay, "test", "-S", wayDir+"/p.sock")
		if err == nil {
			break
		}
		if ctx.Err() != nil || time.Now().After(until) {
			lctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			logs, _ := podman(lctx, "logs", "--tail", "5", relay)
			cancel()
			said := "the box's way out did not come up"
			if why := firstLine(out + " " + logs); why != "" {
				said += ": " + why
			}
			return fail(&NotMade{Step: "relay", Said: said})
		}
	}
	return volume, level, remove, nil
}

// mcsLevel is a random SELinux level for one run: two different categories of the 1024 there are.
func mcsLevel() (string, error) {
	var c [2]int64
	for c[0] == c[1] {
		for i := range c {
			n, err := rand.Int(rand.Reader, big.NewInt(1024))
			if err != nil {
				return "", err
			}
			c[i] = n.Int64()
		}
	}
	if c[0] > c[1] {
		c[0], c[1] = c[1], c[0]
	}
	return fmt.Sprintf("s0:c%d,c%d", c[0], c[1]), nil
}

func removeVolume(name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	podman(ctx, "volume", "rm", "-f", name)
}

// sweepWayVolumes removes the volumes left by runs that were killed hard. Sweep removes their relay containers first; a
// volume that still has a container stays, as podman refuses to remove it.
func sweepWayVolumes(ctx context.Context) {
	out, err := podman(ctx, "volume", "ls", "--format", "json", "--filter", "label="+LabelBox+"=1")
	if err != nil {
		return
	}
	var vs []struct {
		Name   string
		Labels map[string]string
	}
	if json.Unmarshal([]byte(out), &vs) != nil {
		return
	}
	now := time.Now().Unix()
	for _, v := range vs {
		if stale(v.Labels, now) {
			podman(ctx, "volume", "rm", v.Name) // without -f: one that is in use stays
		}
	}
}

// stale reports whether what carries these labels is past its deadline or its maker is gone.
func stale(labels map[string]string, now int64) bool {
	d, err := strconv.ParseInt(labels[LabelDeadline], 10, 64)
	owner := labels[LabelOwner]
	return err == nil && d < now || owner != "" && !ownerAlive(owner)
}
