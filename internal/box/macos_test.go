package box

// The macOS paths, run on Linux by setting goos. Nothing here has run on a Mac.
// The whole box suite takes the same paths with real podman when HEXASHIP_TEST_GOOS=darwin.

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if v := os.Getenv("HEXASHIP_TEST_GOOS"); v != "" {
		goos = v
	}
	os.Exit(m.Run())
}

func as(t *testing.T, system string) {
	t.Helper()
	t.Cleanup(SetGOOSForTest(system))
}

// fakePodman points Podman at a shell script for one test and returns the file its arguments are logged to.
func fakePodman(t *testing.T, script string) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	bin := filepath.Join(dir, "podman")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"$*\" >>'"+log+"'\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	old := Podman
	Podman = bin
	t.Cleanup(func() { Podman = old })
	return log
}

// shortDir is a folder a unix socket fits in, however long TMPDIR or the test's name is: its path has a small limit.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "hx")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// bridged runs the real box end of the bridge on this computer, joined to serveBridge as `podman exec -i` would join them, in
// front of a unix server that handles each connection with serve. It returns the address the box end listens on.
func bridged(t *testing.T, serve func(net.Conn)) string {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3")
	}
	dir := shortDir(t)
	sock := filepath.Join(dir, "p.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	if serve == nil {
		ln.Close() // the socket is gone: every connection is refused
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serve(c)
		}
	}()
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := free.Addr().String()
	_, port, _ := net.SplitHostPort(addr)
	free.Close()
	ready := filepath.Join(dir, "ready")
	ctx, cancel := context.WithCancel(context.Background())
	c := exec.CommandContext(ctx, "python3", "-I", "-c", bridgeScript, port, ready)
	in, err := c.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var errOut bytes.Buffer
	c.Stderr = &errOut
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		serveBridge(out, in, func() (net.Conn, error) { return net.Dial("unix", sock) })
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("the bridge did not stop")
		}
		c.Wait()
		if t.Failed() {
			t.Log(errOut.String())
		}
	})
	for i := 0; ; i++ {
		if _, err := os.Stat(ready); err == nil {
			return addr
		}
		if i > 500 {
			t.Fatal("the box end did not start: ", errOut.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Many connections at once, each far larger than the window both ways, arrive whole, and a half-close travels through.
func TestBridgeCarriesConnections(t *testing.T) {
	carriesConnections(t)
}

// A Mac's own python3, and many images' one, are older than 3.12, where two drain() calls at once on one full writer fail.
// The same traffic with a box end that fails on that under any Python, every drain() made to yield so that two can meet.
func TestBridgeDrainsOneAtATime(t *testing.T) {
	old := bridgeScript
	t.Cleanup(func() { bridgeScript = old })
	bridgeScript = `import asyncio
_drain, _busy = asyncio.StreamWriter.drain, set()
async def drain(self):
    assert self not in _busy, 'two drain() calls at once'
    _busy.add(self)
    try:
        await asyncio.sleep(0)
        await _drain(self)
    finally:
        _busy.discard(self)
asyncio.StreamWriter.drain = drain
` + old
	carriesConnections(t)
}

func carriesConnections(t *testing.T) {
	t.Helper()
	addr := bridged(t, func(c net.Conn) {
		defer c.Close()
		b, _ := io.ReadAll(c) // answers only after the box's end of file
		c.Write(b)
		c.Write([]byte("END"))
	})
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			want := bytes.Repeat([]byte{byte('a' + i)}, 3*bridgeWindow+i)
			c, err := net.Dial("tcp", addr)
			if err != nil {
				t.Error(err)
				return
			}
			defer c.Close()
			c.SetDeadline(time.Now().Add(30 * time.Second))
			if _, err := c.Write(want); err != nil {
				t.Error(err)
				return
			}
			c.(*net.TCPConn).CloseWrite()
			got, err := io.ReadAll(c)
			if err != nil || !bytes.Equal(got, append(want, "END"...)) {
				t.Errorf("connection %d: got %d of %d bytes, %v", i, len(got), len(want)+3, err)
			}
		}()
	}
	wg.Wait()
}

// A connection nobody reads does not hold up the others.
func TestBridgeStalledConnectionDoesNotBlockOthers(t *testing.T) {
	addr := bridged(t, func(c net.Conn) {
		defer c.Close()
		one := make([]byte, 1)
		if _, err := io.ReadFull(c, one); err != nil {
			return
		}
		if one[0] == 'F' { // flood
			chunk := make([]byte, 64<<10)
			for {
				if _, err := c.Write(chunk); err != nil {
					return
				}
			}
		}
		c.Write([]byte("pong"))
	})
	stalled, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	stalled.Write([]byte("F"))
	time.Sleep(300 * time.Millisecond)
	for range 3 {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		c.SetDeadline(time.Now().Add(10 * time.Second))
		c.Write([]byte("p"))
		got, err := io.ReadAll(c)
		if string(got) != "pong" {
			t.Fatalf("got %q %v", got, err)
		}
		c.Close()
	}
	stalled.Close()
}

// When the host end drops a stream, the program in the box is told at once and does not wait for its own timeout.
func TestBridgeClosesWhatTheHostRefuses(t *testing.T) {
	c, err := net.Dial("tcp", bridged(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if got, err := io.ReadAll(c); err != nil || len(got) != 0 {
		t.Errorf("the connection was left open: %q %v", got, err)
	}
}

func boxFrame(id uint32, kind byte, data []byte) []byte { return frame(id, kind, data) }

// discarding takes what is written to it and never answers.
func discarding() (net.Conn, error) {
	a, c := net.Pipe()
	go io.Copy(io.Discard, c)
	return a, nil
}

// What the box sends is untrusted: a box that breaks the protocol loses its bridge.
func TestBridgeRefusesABoxThatBreaksTheRules(t *testing.T) {
	big := binary.BigEndian.AppendUint32(append(binary.BigEndian.AppendUint32(nil, 1), frameData), bridgeChunk+1)
	flood := boxFrame(1, frameOpen, nil)
	for range bridgeWindow/bridgeChunk + 2 { // nothing reads the other end, so this cannot drain
		flood = append(flood, boxFrame(1, frameData, make([]byte, bridgeChunk))...)
	}
	stuck := func() (net.Conn, error) { a, _ := net.Pipe(); return a, nil }
	eof := append(boxFrame(1, frameOpen, nil), boxFrame(1, frameEOF, nil)...)
	for name, in := range map[string][]byte{
		"data after a stream's end of file": append(eof, boxFrame(1, frameData, []byte("x"))...),
		"a stream number again":             slices.Concat(boxFrame(2, frameOpen, nil), boxFrame(1, frameOpen, nil)),
		"an oversized frame":                big,
		"an open stream opened":             append(boxFrame(1, frameOpen, nil), boxFrame(1, frameOpen, nil)...),
		"more than the window":              flood,
	} {
		var out lockedBuffer
		if err := serveBridge(bytes.NewReader(in), &out, stuck); !errors.Is(err, errBridgeBroken) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Past the limit a stream is refused, which is not a break.
	var in []byte
	for id := range uint32(bridgeMax + 20) {
		in = append(in, boxFrame(id+1, frameOpen, nil)...)
	}
	dials := 0
	var out lockedBuffer
	if err := serveBridge(bytes.NewReader(in), &out, func() (net.Conn, error) { dials++; return stuck() }); errors.Is(err, errBridgeBroken) {
		t.Error(err)
	}
	if dials != bridgeMax {
		t.Errorf("%d connections opened, the limit is %d", dials, bridgeMax)
	}
}

// stuckWriter is a box that has stopped reading: every write waits until the bridge gives up and closes it.
type stuckWriter struct {
	once   sync.Once
	closed chan struct{}
}

func (w *stuckWriter) Write([]byte) (int, error) { <-w.closed; return 0, io.ErrClosedPipe }
func (w *stuckWriter) Close() error              { w.once.Do(func() { close(w.closed) }); return nil }

// counted hands out frames made by next, up to n of them, and notes the most goroutines and, every heapEvery frames, the
// most live heap there was meanwhile.
type counted struct {
	n, i, most int
	heapEvery  int
	heap       uint64
	next       func(i int) []byte
	rest       []byte
}

func liveHeap() uint64 {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

func (c *counted) Read(p []byte) (int, error) {
	if len(c.rest) == 0 {
		if c.i == c.n {
			return 0, io.EOF
		}
		c.rest = c.next(c.i)
		c.i++
		if c.heapEvery > 0 && c.i%c.heapEvery == 0 {
			c.heap = max(c.heap, liveHeap())
		}
	}
	if c.i%64 == 0 {
		c.most = max(c.most, runtime.NumGoroutine())
	}
	n := copy(p, c.rest)
	c.rest = c.rest[n:]
	return n, nil
}

// A box that does not read and floods the host leaves only so many goroutines behind, however long it goes on.
func TestBridgeStaysSmallWhenTheBoxDoesNotRead(t *testing.T) {
	refusing := func() (net.Conn, error) { return nil, errors.New("no") }
	for _, c := range []struct {
		name  string
		dial  func() (net.Conn, error)
		next  func(i int) []byte
		every bool // every run of these frames ends in a break
	}{
		{"refused opens", refusing, func(i int) []byte { return boxFrame(uint32(i+1), frameOpen, nil) }, true},
		{"opens past the limit", discarding, func(i int) []byte { return boxFrame(uint32(i+1), frameOpen, nil) }, true},
		// Each stream is opened, given a byte so there is an answer to write, and closed again. It breaks only if the closed
		// streams' goroutines fall far enough behind.
		{"open, write, close", discarding, func(i int) []byte {
			id := uint32(i + 1)
			return slices.Concat(boxFrame(id, frameOpen, nil), boxFrame(id, frameData, []byte("x")), boxFrame(id, frameClose, nil))
		}, false},
	} {
		before := runtime.NumGoroutine()
		in := &counted{n: 100_000, next: c.next}
		w := &stuckWriter{closed: make(chan struct{})}
		err := make(chan error, 1)
		go func() { err <- serveBridge(in, w, c.dial) }()
		select {
		case e := <-err:
			if c.every && !errors.Is(e, errBridgeBroken) {
				t.Errorf("%s: %v after %d frames", c.name, e, in.i)
			}
		case <-time.After(2 * time.Minute):
			t.Fatalf("%s: the bridge is stuck", c.name)
		}
		// Each stream has two goroutines here and two more on the far side of the test's pipe.
		if limit := before + 4*bridgeMax + 20; in.most > limit {
			t.Errorf("%s: %d goroutines, at most %d expected", c.name, in.most, limit)
		}
		for i := 0; runtime.NumGoroutine() > before+5; i++ {
			if i > 500 {
				t.Errorf("%s: %d goroutines left, %d before", c.name, runtime.NumGoroutine(), before)
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// A box floods tiny frames while it reads nothing: the host holds one buffer a stream, and only so many bytes in all.
func TestBridgeHeapStaysSmallUnderTinyFrames(t *testing.T) {
	stuck := func() (net.Conn, error) { a, _ := net.Pipe(); return a, nil }
	opened := func(streams int, size int) func(i int) []byte {
		return func(i int) []byte {
			if i < streams {
				return boxFrame(uint32(i+1), frameOpen, nil)
			}
			return boxFrame(uint32(i%streams+1), frameData, make([]byte, size))
		}
	}
	for _, c := range []struct {
		name    string
		streams int
		size    int
		says    string
	}{
		{"empty frames", 1, 0, "an empty data frame"},
		{"one-byte frames, one stream", 1, 1, "a stream may have waiting"},
		{"one-byte frames, every stream", bridgeMax, 1, "together"},
	} {
		before := liveHeap()
		in := &counted{n: 20_000_000, next: opened(c.streams, c.size), heapEvery: 500_000}
		if c.streams == 1 {
			in.heapEvery = 20_000
		}
		err := serveBridge(in, &stuckWriter{closed: make(chan struct{})}, stuck)
		if !errors.Is(err, errBridgeBroken) || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v after %d frames", c.name, err, in.i)
		}
		// The budget, the buffers' spare room and a buffer or two for each stream.
		if limit := before + 2*bridgeBudget + 2*bridgeMax*bridgeChunk; in.heap > limit {
			t.Errorf("%s: %d MB of heap, at most %d expected", c.name, (in.heap-before)>>20, (limit-before)>>20)
		}
		t.Logf("%s: broke after %d frames, %d KB more heap at most", c.name, in.i, int64(max(in.heap, before)-before)>>10)
	}
}

// Every stream is filled to its window and then drained by a proxy that does read: no emptied buffer is kept, so the heap
// stays near what the budget allows, not near a window for every stream.
func TestBridgeGivesBackDrainedBuffers(t *testing.T) {
	gate := make(chan struct{})
	dial := func() (net.Conn, error) {
		a, c := net.Pipe()
		go func() {
			small := make([]byte, 512) // small, so the test itself holds little
			for range gate {           // one turn for each window to be read
				for got := 0; got < bridgeWindow; {
					n, err := c.Read(small)
					if err != nil {
						return
					}
					got += n
				}
				return
			}
		}()
		return a, nil
	}
	in, box := io.Pipe()
	out := make(boxEnd, 64)
	done := make(chan error, 1)
	go func() { done <- serveBridge(in, out, dial) }()
	before := liveHeap()
	chunk := make([]byte, bridgeChunk)
	for id := range uint32(bridgeMax) {
		box.Write(boxFrame(id+1, frameOpen, nil))
		for range bridgeWindow / bridgeChunk {
			box.Write(boxFrame(id+1, frameData, chunk))
		}
		select {
		case gate <- struct{}{}: // this stream's proxy starts reading
		case err := <-done:
			t.Fatalf("stream %d: %v", id+1, err)
		}
		for acked := 0; acked < bridgeWindow; {
			select {
			case f := <-out:
				if f[4] != frameAck {
					t.Fatalf("stream %d: frame of kind %d", id+1, f[4])
				}
				acked += int(binary.BigEndian.Uint32(f[frameHeader:]))
			case <-time.After(10 * time.Second):
				t.Fatalf("stream %d: %d of %d bytes acked", id+1, acked, bridgeWindow)
			}
		}
	}
	after := liveHeap()
	if limit := before + bridgeBudget + 2*bridgeMax*bridgeChunk; after > limit {
		t.Errorf("%d MB more heap with every stream drained, at most %d expected", (after-before)>>20, (limit-before)>>20)
	}
	t.Logf("%d streams filled and drained: %d KB more heap", bridgeMax, int64(max(after, before)-before)>>10)
	box.Close()
	<-done
}

// closedOnce counts the connections the bridge holds open to the proxy.
type closedOnce struct {
	net.Conn
	once sync.Once
	open *atomic.Int64
}

func (c *closedOnce) Close() error {
	c.once.Do(func() { c.open.Add(-1) })
	return c.Conn.Close()
}

func (c *closedOnce) CloseWrite() error { return c.Conn.(*net.UnixConn).CloseWrite() }

// boxEnd plays the box: it hands the frames the host writes to a test.
type boxEnd chan []byte

func (b boxEnd) Write(f []byte) (int, error) { b <- append([]byte(nil), f...); return len(f), nil }

// A stream both sides have half closed is over: its socket is closed and it takes no place, however many there were.
func TestBridgeDropsStreamsBothSidesClosed(t *testing.T) {
	dir := shortDir(t)
	sock := filepath.Join(dir, "p.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(io.Discard, c); c.Close() }() // hangs up once the box's end of file arrives
		}
	}()
	var open atomic.Int64
	in, box := io.Pipe()
	out := make(boxEnd, 64)
	done := make(chan error, 1)
	go func() {
		done <- serveBridge(in, out, func() (net.Conn, error) {
			c, err := net.Dial("unix", sock)
			if err != nil {
				return nil, err
			}
			open.Add(1)
			return &closedOnce{Conn: c, open: &open}, nil
		})
	}()
	for id := range uint32(2*bridgeMax + 10) {
		box.Write(append(boxFrame(id+1, frameOpen, nil), boxFrame(id+1, frameEOF, nil)...))
		select {
		case f := <-out:
			if f[4] != frameEOF {
				t.Fatalf("stream %d was answered with kind %d: earlier streams still take places", id+1, f[4])
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("stream %d was not answered", id+1)
		}
		if n := open.Load(); n > 32 {
			t.Fatalf("%d sockets open after %d streams", n, id+1)
		}
	}
	for i := 0; open.Load() != 0; i++ {
		if i > 500 {
			t.Fatalf("%d sockets left open", open.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}
	box.Close()
	<-done
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func TestPrintableDropsTerminalCodes(t *testing.T) {
	if got := printable("a\x1b]52;c;x\x07 b\r\u009b\u202ec\n"); got != "a]52;c;x bc" {
		t.Errorf("%q", got)
	}
}

// The disk decides, not the spelling: what a login folder links to, or what is reached by another way, is the same folder.
func TestMacMountRulesGoByTheFolderItself(t *testing.T) {
	uh := resolve(t.TempDir())
	t.Setenv("HOME", uh)
	t.Setenv("HEXASHIP_HOME", filepath.Join(uh, ".hexaship"))
	for _, d := range []string{"dotfiles/aws", ".hexaship/work/j1", "other"} {
		if err := os.MkdirAll(filepath.Join(uh, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := func(old, name string) {
		if err := os.Symlink(filepath.Join(uh, old), filepath.Join(uh, name)); err != nil {
			t.Fatal(err)
		}
	}
	link("dotfiles/aws", ".aws")
	link("dotfiles", "also")
	for _, p := range []string{"dotfiles/aws", "dotfiles"} {
		d := filepath.Join(uh, p)
		as(t, "darwin")
		if _, err := checkMount(Mount{Host: d, Path: "/x"}); err == nil {
			t.Errorf("macOS allows %s, which ~/.aws links to", p)
		}
		as(t, "linux")
		if _, err := checkMount(Mount{Host: d, Path: "/x"}); err != nil {
			t.Errorf("Linux rules changed for %s: %v", p, err)
		}
	}
	as(t, "darwin")
	if _, err := checkMount(Mount{Host: filepath.Join(uh, "other"), Path: "/x"}); err != nil {
		t.Errorf("an ordinary folder: %v", err)
	}
	// Another spelling that the disk says is the same folder.
	if rel, ok := where(filepath.Join(uh, "also", "aws"), filepath.Join(uh, "dotfiles")); ok {
		t.Errorf("a link is not the folder itself: %q", rel)
	}
	if rel, ok := where(filepath.Join(uh, "also", "aws"), filepath.Join(uh, "dotfiles", "aws")); !ok || rel != "." {
		t.Errorf("the same folder by another way: %q %v", rel, ok)
	}
	// Names alone still count, in any case, for what is not there; the answer keeps p's spelling.
	if rel, ok := where(filepath.Join(uh, ".HexaShip", "Work", "J9"), filepath.Join(uh, ".hexaship")); !ok || rel != "Work/J9" {
		t.Errorf("by name: %q %v", rel, ok)
	}
	for _, p := range []string{"/.nofollow/Users/x/.ssh", "/.resolve/1/Users", "/.VOL/16777220/2"} {
		if !macAlias(p) {
			t.Errorf("%s is another door", p)
		}
	}
	if macAlias("/Users/x/.volumes") {
		t.Error("an ordinary path is refused")
	}
	// A symlink inside Home is refused as on Linux, however Home is spelled.
	link("other", ".hexaship/work/j1/out")
	if _, err := checkMount(Mount{Host: filepath.Join(uh, ".hexaship", "work", "j1", "out"), Path: "/x"}); err == nil {
		t.Error("a link out of a job folder")
	}
}

// Code in a real box stops the bridge and writes frames as if it were the bridge: the host drops that box's way out, and the
// box still ends and is cleaned up.
func TestABoxThatForgesFramesLosesItsBridge(t *testing.T) {
	needPodman(t)
	as(t, "darwin")
	var said lockedBuffer
	log.SetOutput(&said)
	defer log.SetOutput(os.Stderr)
	out, code := run(t, Spec{Net: NetPackages, Timeout: 2 * time.Minute}, `python3 -c "
import os, signal, struct, time
for d in os.listdir('/proc'):
    if d.isdigit():
        args = open('/proc/' + d + '/cmdline', 'rb').read().split(bytes(1))
        if len(args) > 2 and args[1] == b'-I':
            os.kill(int(d), signal.SIGSTOP)
            f = os.open('/proc/' + d + '/fd/1', os.O_WRONLY)
            os.write(f, struct.pack('>IBI', 7777777, 1, 0) * 2)
            time.sleep(3)
            print('forged')
"`)
	if code != 0 || out != "forged" {
		t.Errorf("%d %q", code, out)
	}
	said.mu.Lock()
	defer said.mu.Unlock()
	if got := said.b.String(); !strings.Contains(got, "closed the way out") || !strings.Contains(got, "a stream that is open") {
		t.Errorf("the host said %q", got)
	}
}

// On macOS nothing of the proxy is mounted and podman passes no proxy settings on; on Linux the arguments are as before.
func TestCreateArgumentsByOS(t *testing.T) {
	for _, system := range []string{"linux", "darwin"} {
		as(t, system)
		log := fakePodman(t, `[ "$1" != wait ] || exit 1`)
		_, cleanup, err := Command(context.Background(), Spec{Net: NetPackages, Cmd: []string{"true"}})
		if err != nil {
			t.Fatal(err)
		}
		cleanup()
		b, _ := os.ReadFile(log)
		create, _, _ := strings.Cut(string(b), "\nrm ")
		mac := system == "darwin"
		for s, want := range map[string]bool{
			"--network none": true, "--cap-drop=ALL": true, "--userns=keep-id": true, "--memory 4096m": true,
			"destination=/run/hxproxy": !mac, "UNIX-CONNECT:/run/hxproxy/p.sock": !mac,
			"--http-proxy=false": mac, bridgeReady: mac,
		} {
			if strings.Contains(create, s) != want {
				t.Errorf("%s: %q in the arguments should be %v:\n%s", system, s, want, create)
			}
		}
	}
}

// A Mac's disk ignores case, and its logins live in Library too.
func TestMacMountRules(t *testing.T) {
	uh := t.TempDir()
	t.Setenv("HOME", uh)
	t.Setenv("HEXASHIP_HOME", filepath.Join(uh, ".hexaship"))
	mk := func(p string) string {
		d := filepath.Join(uh, p)
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		return d
	}
	mk(".hexaship/work/j1")
	for _, p := range []string{".SSH", ".Config/GH", "Library", "Library/Keychains", "library/x", ".HEXASHIP/gh-app",
		".local/share/containers/podman/machine", ".config/containers", ".zsh_sessions"} {
		d := mk(p)
		as(t, "darwin")
		if _, err := checkMount(Mount{Host: d, Path: "/x"}); err == nil {
			t.Errorf("macOS allows %s", p)
		}
	}
	as(t, "darwin")
	if _, err := checkMount(Mount{Host: filepath.Join(uh, ".hexaship/work/j1"), Path: "/x"}); err != nil {
		t.Errorf("a job folder: %v", err)
	}
	as(t, "linux")
	if _, err := checkMount(Mount{Host: filepath.Join(uh, "Library"), Path: "/x"}); err != nil {
		t.Errorf("Linux rules changed: %v", err)
	}
	if runtime.GOOS == "linux" {
		as(t, "darwin")
		for _, d := range []string{"/etc", "/usr/../etc"} {
			if _, err := checkMount(Mount{Host: d, Path: "/x"}); err == nil {
				t.Errorf("macOS allows %s", d)
			}
		}
	}
}

func TestMacReadyNamesTheMachineStep(t *testing.T) {
	as(t, "darwin")
	info := func(rootless, cpus, list string) string {
		return `case "$1 $2" in
"machine list") echo '` + list + `' ;;
"info --format") case "$3" in
  *Rootless*) ` + rootless + ` ;;
  *) echo ` + cpus + ` ;;
  esac ;;
esac`
	}
	const stopped = `[{"Name":"podman-machine-default","Default":true,"Running":false}]`
	for _, c := range []struct{ name, script, want string }{
		{"no machine", info("exit 125", "8", "[]"), "podman machine init"},
		{"stopped", info("exit 125", "8", stopped), "podman machine start"},
		{"rootful", info("echo false", "8", "[]"), "--rootful=false"},
		{"too small", info("echo true", "2", "[]"), "--cpus 4"},
	} {
		fakePodman(t, c.script)
		if err := Ready(context.Background()); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	fakePodman(t, info("echo true", "8", "[]"))
	if err := Ready(context.Background()); err != nil {
		t.Errorf("a good machine: %v", err)
	}
	log := fakePodman(t, info("echo true", "8", stopped))
	if !MachineStopped(context.Background()) {
		t.Error("a stopped machine is not seen")
	}
	if err := StartMachine(context.Background(), io.Discard); err != nil {
		t.Error(err)
	}
	if b, _ := os.ReadFile(log); !strings.Contains(string(b), "machine start podman-machine-default\n") {
		t.Errorf("not started: %s", b)
	}
	as(t, "linux")
	if MachineStopped(context.Background()) {
		t.Error("Linux has no podman machine")
	}
}

// Without /proc the owner of a box is named by what ps says.
func TestMacOwnerID(t *testing.T) {
	if _, err := exec.LookPath("ps"); err != nil {
		t.Skip("no ps")
	}
	as(t, "darwin")
	t.Setenv("TZ", "Asia/Kuala_Lumpur")
	id := procID(os.Getpid())
	if !strings.Contains(id, ":") || strings.ContainsAny(id, " \n=") {
		t.Fatalf("owner %q", id)
	}
	t.Setenv("TZ", "America/New_York")
	if !ownerAlive(id) {
		t.Error("this process is not seen as alive")
	}
	// The id is part of a proxy folder's name. A Mac's temp folder is about 50 bytes and a socket path holds 104.
	name := proxyPrefix + strings.ReplaceAll(id, ":", ".") + "-"
	if !InUse(name+"1", proxyPrefix) || len(name+"4294967295/p.sock") > 104-50 {
		t.Errorf("folder name %q", name)
	}
	if ownerAlive(id+"x") || ownerAlive("999999999:x") {
		t.Error("a dead owner is seen as alive")
	}
	t.Setenv("PATH", t.TempDir()) // ps cannot be run
	if !ownerAlive(id) {
		t.Error("a live owner is called dead because ps failed")
	}
	if ownerAlive("999999999:x") {
		t.Error("a pid that is not there is seen as alive")
	}
}
