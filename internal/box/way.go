package box

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// On macOS the boxes run in the podman machine VM, and a unix socket made on the Mac cannot be opened from inside it, so the
// proxy listens on the Mac's loopback instead and Podman's own network carries the box to it. The box sits alone on an
// internal network, which has no route out and no DNS. Beside it a relay container (our image, socat) is on that network and
// on Podman's ordinary one, and forwards one port: to the proxy, as host.containers.internal. So the proxy is still the only
// way out, and the list of what it allows stays outside every box.
//
// The network is created with isolate=strict as defence in depth (podman 5.7 takes it): besides keeping other Podman networks
// apart, it is meant to stop a box using its own network's gateway address, which netavark keeps even on an internal network.
// TestWayLeadsOnlyToTheProxy probes that gateway; it is what shows the option does its work.
//
// Other programs on the Mac can connect to the proxy's port too. It gives them nothing but package downloads and the listed
// hosts; the model relay answers only a call that carries the stand-in login made at random for one run (relay.Relay.Key).

const (
	wayPort    = "3128"
	wayHost    = "host.containers.internal" // the Mac, as a container with a way out sees it
	wayOuter   = "podman"                   // the network rootless Podman makes by itself
	wayStreams = 256                        // connections the relay carries at once
)

// macListen is where the proxy listens for the relay on macOS. Only tests change it: on Linux, which they run on, a
// container reaches the computer by another address than loopback, so in darwin mode there (HEXASHIP_TEST_GOOS) the proxy
// listens on every address while the test runs (docs/macos.md).
var macListen = "127.0.0.1:0"

// startWay makes the network and the relay one box needs to reach the proxy listening on the Mac's port. It returns the
// network the box joins, the relay's address there, and what removes both.
func startWay(ctx context.Context, box string, port int, life time.Duration) (network, addr string, remove func(), err error) {
	network, relay := box+"-net", box+"-way"
	seccomp, err := assetPath("seccomp.json", seccompJSON)
	if err != nil {
		return "", "", nil, err
	}
	deadline := time.Now().Add(createLimit + life + sweepGrace + time.Minute).Unix()
	labels := []string{"--label", LabelBox + "=1", "--label", LabelDeadline + "=" + strconv.FormatInt(deadline, 10),
		"--label", LabelOwner + "=" + ownerID()}
	remove = func() {
		removeContainer(relay)
		removeNetwork(network)
	}
	fail := func(what, out string) (string, string, func(), error) {
		remove()
		if ctx.Err() != nil {
			return "", "", nil, ctx.Err()
		}
		return "", "", nil, fmt.Errorf("box: %s: %s", what, out)
	}
	if out, err := podman(ctx, append(append([]string{"network", "create", "--internal", "--disable-dns", "--opt", "isolate=strict"}, labels...), network)...); err != nil {
		return fail("podman network create", out)
	}
	out, err := podman(ctx, "network", "inspect", "--format", "{{(index .Subnets 0).Subnet}}", network)
	if err != nil {
		return fail("podman network inspect", out)
	}
	subnet, err := netip.ParsePrefix(out)
	if err != nil {
		return fail("the box's network has no address range", out)
	}
	// Always our image, never the box's: that one may come from the repo.
	args := append([]string{"run", "--detach", "--init", "--pull=never", "--name", relay,
		"--network", network + "," + wayOuter, "--http-proxy=false",
		"--cap-drop=ALL", "--security-opt=no-new-privileges", "--security-opt", "seccomp=" + seccomp, "--read-only",
		"--memory", "256m", "--memory-swap", "256m", "--pids-limit", "512", "--log-driver", "none",
		"--timeout", strconv.Itoa(int((createLimit + life).Seconds() + 0.999))}, labels...)
	args = append(args, DefaultImage, "socat",
		"TCP-LISTEN:"+wayPort+",fork,reuseaddr,max-children="+strconv.Itoa(wayStreams)+
			",range="+subnet.String(), // the box only: not what else is on the ordinary network
		"TCP:"+wayHost+":"+strconv.Itoa(port))
	if out, err := podman(ctx, args...); err != nil {
		return fail("the box's way out did not start", out)
	}
	out, err = podman(ctx, "inspect", "--format", "{{json .NetworkSettings.Networks}}", relay)
	if err != nil {
		return fail("podman inspect", out)
	}
	var nets map[string]struct{ IPAddress string }
	if err := json.Unmarshal([]byte(out), &nets); err != nil {
		return fail("podman inspect", out)
	}
	ip, err := netip.ParseAddr(strings.TrimSpace(nets[network].IPAddress))
	if err != nil || !ip.Is4() {
		return fail("the box's way out has no address", out)
	}
	return network, ip.String() + ":" + wayPort, remove, nil
}

func removeNetwork(name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	podman(ctx, "network", "rm", name)
}

// sweepNetworks removes the networks left by runs that were killed hard. Sweep removes their containers first; one that
// still has a container stays, as podman refuses to remove it.
func sweepNetworks(ctx context.Context) {
	out, err := podman(ctx, "network", "ls", "--format", "json", "--filter", "label="+LabelBox+"=1")
	if err != nil {
		return
	}
	var ns []struct {
		Name   string
		Labels map[string]string
	}
	// podman writes the fields of a network in small letters; the decoder matches them in any case.
	if json.Unmarshal([]byte(out), &ns) != nil {
		return
	}
	now := time.Now().Unix()
	for _, n := range ns {
		if stale(n.Labels, now) {
			podman(ctx, "network", "rm", n.Name)
		}
	}
}

// stale reports whether what carries these labels is past its deadline or its maker is gone.
func stale(labels map[string]string, now int64) bool {
	d, err := strconv.ParseInt(labels[LabelDeadline], 10, 64)
	owner := labels[LabelOwner]
	return err == nil && d < now || owner != "" && !ownerAlive(owner)
}
