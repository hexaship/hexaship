package box

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"strings"
	"sync"
	"unicode"
)

// On macOS the boxes run in the podman machine VM, and a unix socket made on the Mac cannot be opened from inside it, so the
// proxy's socket is not mounted. Instead bridge.py runs inside the box (`podman exec -i`), listens on the same
// 127.0.0.1:3128, and every connection travels over that exec's stdin and stdout to here, where it is joined to the proxy's
// socket. The box still has no network card.
//
// What comes from the box is untrusted: code in it can stop bridge.py, stop reading, and write frames of its own. So what one
// box can cost here is bounded (streams, goroutines, bytes and queued frames), one goroutine writes to the box, the reader of
// its frames never waits for that write, and a box that breaks the protocol loses its bridge. It can still ask for no more
// than connections to the proxy, which a Linux box can open on its mounted socket anyway.

//go:embed bridge.py
var bridgeScript string

const (
	bridgePort  = "3128"
	bridgeReady = "/tmp/.hexaship-bridge"
	// bridgeWait holds the box's command back until the bridge listens, so the first request is not refused. It allows three
	// minutes: on a busy computer each podman call can take many seconds.
	bridgeWait = `i=0; while [ ! -e ` + bridgeReady + ` ]; do i=$((i+1)); if [ $i -gt 1800 ]; then ` +
		`echo "hexaship: the box's way out did not start" >&2; exit 125; fi; sleep 0.1; done; exec "$@"`
)

// Frame kinds, as in bridge.py.
const (
	frameOpen byte = iota + 1
	frameData
	frameEOF
	frameClose
	frameAck
)

const (
	frameHeader  = 9
	bridgeChunk  = 32 << 10
	bridgeWindow = 256 << 10 // bytes a side may send on a stream before the other says it has passed them on
	bridgeBudget = 8 << 20   // bytes from the box waiting to be written, all its streams together
	bridgeMax    = 256       // streams at once
	bridgeQueue  = 16        // frames the streams have waiting to be written; a stream waits for a place
	refuseQueue  = bridgeMax // refusals waiting to be written; the reader of frames never waits, so more than this ends the bridge
)

var errBridgeBroken = errors.New("box: the box broke the rules of its way out")

func broken(why string) error { return fmt.Errorf("%w: %s", errBridgeBroken, why) }

// startBridge serves the box's way out for as long as ctx lasts. The box need not be running yet. The returned func waits for
// it to end; cancel ctx first.
func startBridge(ctx context.Context, name, sock string) (wait func()) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		if out, err := podman(ctx, "wait", "--condition=running", name); err != nil {
			if ctx.Err() == nil {
				log.Printf("box: the way out of %s did not start: %s", name, printable(firstLine(out)))
			}
			return
		}
		// -I and /: nothing in the repo or the box's Python settings is loaded into the bridge.
		c, err := podmanCmd(ctx, "exec", "--interactive", "--detach-keys=", "--workdir=/", name,
			"python3", "-I", "-c", bridgeScript, bridgePort, bridgeReady)
		if err != nil {
			log.Printf("box: the way out of %s did not start: %v", name, err)
			return
		}
		var said capped // what podman, or the bridge, had to say
		c.Stderr = &said
		in, err := c.StdinPipe()
		if err != nil {
			return
		}
		out, err := c.StdoutPipe()
		if err != nil {
			return
		}
		if err := c.Start(); err != nil {
			log.Printf("box: the way out of %s did not start: %v", name, err)
			return
		}
		err = serveBridge(out, in, func() (net.Conn, error) { return net.Dial("unix", sock) })
		in.Close()
		if errors.Is(err, errBridgeBroken) { // the box may keep the exec running, so it is not waited for
			log.Printf("box: closed the way out of %s: %v", name, err)
			c.Process.Kill()
		}
		err = c.Wait() // fails whenever the box ends first, which is the usual way
		if s := printable(firstLine(said.String())); s != "" && ctx.Err() == nil {
			log.Printf("box: the way out of %s: %s", name, s)
		}
		debugf("bridge: %v", err)
	}()
	return func() { <-done }
}

// printable drops control and other invisible characters, so what a box wrote cannot drive the person's terminal.
func printable(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, s))
}

// capped keeps the first 4 KB written to it; code in the box can write to the bridge's stderr.
type capped struct{ bytes.Buffer }

func (c *capped) Write(p []byte) (int, error) {
	c.Buffer.Write(p[:min(len(p), max(0, 4096-c.Len()))])
	return len(p), nil
}

type bridge struct {
	out    chan []byte   // frames from the streams' goroutines
	refuse chan []byte   // the reader's refusals
	done   chan struct{} // closed when the bridge ends

	mu      sync.Mutex
	streams map[uint32]*stream
	live    int // streams whose goroutines have not all returned, ended ones included
	queued  int // bytes in all the streams' in
}

type stream struct {
	conn    net.Conn
	changed *sync.Cond    // on the bridge's mu: this stream got data, credit, or ended
	gone    chan struct{} // closed when the stream is dropped
	in      []byte        // from the box, not yet written to conn: one buffer, however small the frames it came in
	eof     bool          // the box sends no more
	credit  int           // bytes we may still send to the box
	closed  bool
	running int // its goroutines that have not returned
}

func frame(id uint32, kind byte, data []byte) []byte {
	f := make([]byte, frameHeader, frameHeader+len(data))
	binary.BigEndian.PutUint32(f, id)
	f[4] = kind
	binary.BigEndian.PutUint32(f[5:], uint32(len(data)))
	return append(f, data...)
}

// send queues a stream's frame, waiting for a place until the stream is dropped or the bridge ends.
func (b *bridge) send(s *stream, id uint32, kind byte, data []byte) bool {
	select {
	case b.out <- frame(id, kind, data):
		return true
	case <-s.gone:
	case <-b.done:
	}
	return false
}

// write is the only writer to the box. When the box's end stops taking frames they are dropped, so nobody waits for them.
func (b *bridge) write(w io.Writer) {
	failed := false
	for {
		var f []byte
		select {
		case f = <-b.refuse:
		case f = <-b.out:
		case <-b.done:
			return
		}
		if !failed {
			_, err := w.Write(f)
			failed = err != nil
		}
	}
}

// end drops a stream; tell says whether the box still has to hear of it. Only the stream's own goroutines ask for that: they
// may wait for a place in the queue, the reader of frames may not.
func (b *bridge) end(id uint32, s *stream, tell bool) {
	b.mu.Lock()
	if s.closed {
		b.mu.Unlock()
		return
	}
	s.closed = true
	close(s.gone)
	b.queued -= len(s.in)
	s.in = nil
	if b.streams[id] == s {
		delete(b.streams, id)
	}
	s.changed.Broadcast()
	b.mu.Unlock()
	s.conn.Close()
	if tell {
		select {
		case b.out <- frame(id, frameClose, nil):
		case <-b.done:
		}
	}
}

// serveBridge reads the box's frames from r until it ends or breaks the protocol, and writes the answers to w. A broken
// protocol is an errBridgeBroken. w must be closable if a write to it can block.
func serveBridge(r io.Reader, w io.Writer, dial func() (net.Conn, error)) error {
	b := &bridge{out: make(chan []byte, bridgeQueue), refuse: make(chan []byte, refuseQueue), done: make(chan struct{}),
		streams: map[uint32]*stream{}}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); b.write(w) }()
	defer func() {
		b.mu.Lock()
		open := make(map[uint32]*stream, len(b.streams))
		for id, s := range b.streams {
			open[id] = s
		}
		b.mu.Unlock()
		close(b.done)
		for id, s := range open {
			b.end(id, s, false)
		}
		if c, ok := w.(io.Closer); ok {
			c.Close() // frees a write the box will never read
		}
		wg.Wait()
	}()
	refused := func(id uint32) error {
		select {
		case b.refuse <- frame(id, frameClose, nil):
			return nil
		default:
			return broken("it opens streams and does not read the refusals")
		}
	}
	// run starts one of a stream's two goroutines. When both have returned the stream is over, half closed by each side or
	// not: it is dropped and its socket closed.
	run := func(id uint32, s *stream, f func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f()
			b.mu.Lock()
			s.running--
			over := s.running == 0
			if over {
				b.live--
			}
			b.mu.Unlock()
			if over {
				b.end(id, s, false)
			}
		}()
	}
	var head [frameHeader]byte
	var highest uint32 // the highest stream id opened so far: bridge.py counts up
	for {
		if _, err := io.ReadFull(r, head[:]); err != nil {
			return err
		}
		id, kind, n := binary.BigEndian.Uint32(head[:]), head[4], binary.BigEndian.Uint32(head[5:])
		if n > bridgeChunk {
			return broken("an oversized frame")
		}
		data := make([]byte, n)
		if _, err := io.ReadFull(r, data); err != nil {
			return err
		}
		b.mu.Lock()
		s := b.streams[id]
		room := b.live < bridgeMax && len(b.streams) < bridgeMax
		b.mu.Unlock()
		switch {
		case kind == frameOpen:
			if s != nil {
				return broken("it opened a stream that is open")
			}
			if id <= highest {
				return broken("it used a stream number again")
			}
			highest = id
			var conn net.Conn
			var err error
			if room {
				conn, err = dial()
			} else {
				err = errors.New("too many streams")
			}
			if err != nil {
				debugf("bridge: refused stream %d: %v", id, err)
				if err := refused(id); err != nil {
					return err
				}
				continue
			}
			s = &stream{conn: conn, changed: sync.NewCond(&b.mu), gone: make(chan struct{}), credit: bridgeWindow, running: 2}
			b.mu.Lock()
			b.streams[id] = s
			b.live++
			b.mu.Unlock()
			run(id, s, func() { b.toBox(id, s) })
			run(id, s, func() { b.toProxy(id, s) })
		case s == nil: // a stream that already ended
		case kind == frameData:
			if len(data) == 0 {
				return broken("an empty data frame")
			}
			why := ""
			b.mu.Lock()
			switch {
			case s.closed: // dropped since it was looked up
			case s.eof:
				why = "data after a stream's end of file"
			case len(s.in)+len(data) > bridgeWindow:
				why = "more data than a stream may have waiting"
			case b.queued+len(data) > bridgeBudget:
				why = "more data than its streams may have waiting together"
			default:
				s.in = append(s.in, data...)
				b.queued += len(data)
				s.changed.Broadcast()
			}
			b.mu.Unlock()
			if why != "" {
				return broken(why)
			}
		case kind == frameEOF:
			b.mu.Lock()
			s.eof = true
			s.changed.Broadcast()
			b.mu.Unlock()
		case kind == frameAck && len(data) == 4:
			b.mu.Lock()
			s.credit += int(min(binary.BigEndian.Uint32(data), bridgeWindow))
			s.credit = min(s.credit, bridgeWindow)
			s.changed.Broadcast()
			b.mu.Unlock()
		case kind == frameClose:
			b.end(id, s, false)
		}
	}
}

// toBox copies what the proxy answers to the box, no faster than the box takes it. Its end of file leaves the other way open.
func (b *bridge) toBox(id uint32, s *stream) {
	buf := make([]byte, 4<<10) // grown to a whole frame once a read fills it: many streams carry next to nothing
	for {
		b.mu.Lock()
		for s.credit <= 0 && !s.closed {
			s.changed.Wait()
		}
		room, closed := min(s.credit, bridgeChunk), s.closed
		b.mu.Unlock()
		if closed {
			return
		}
		full := room >= len(buf)
		n, err := s.conn.Read(buf[:min(room, len(buf))])
		if n > 0 {
			b.mu.Lock()
			s.credit -= n
			b.mu.Unlock()
			if !b.send(s, id, frameData, buf[:n]) {
				b.end(id, s, false)
				return
			}
			if full && n == len(buf) && len(buf) < bridgeChunk {
				buf = make([]byte, bridgeChunk)
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				b.send(s, id, frameEOF, nil)
			} else {
				b.end(id, s, true)
			}
			return
		}
	}
}

// toProxy writes what the box sent to the proxy and says how much has gone.
func (b *bridge) toProxy(id uint32, s *stream) {
	var buf []byte // made when the first data comes
	for {
		b.mu.Lock()
		for len(s.in) == 0 && !s.eof && !s.closed {
			s.changed.Wait()
		}
		if s.closed {
			b.mu.Unlock()
			return
		}
		if len(s.in) == 0 {
			b.mu.Unlock()
			if c, ok := s.conn.(interface{ CloseWrite() error }); ok {
				c.CloseWrite()
			}
			return
		}
		if buf == nil {
			buf = make([]byte, bridgeChunk)
		}
		data := buf[:copy(buf, s.in)]
		s.in = s.in[:copy(s.in, s.in[len(data):])] // moved down, so the one buffer is used again
		// The budget counts bytes, so a buffer must not stay far larger than what is in it.
		switch {
		case len(s.in) == 0:
			s.in = nil
		case cap(s.in) > bridgeChunk && cap(s.in) > 4*len(s.in):
			rest := make([]byte, len(s.in))
			copy(rest, s.in)
			s.in = rest
		}
		b.queued -= len(data)
		b.mu.Unlock()
		if _, err := s.conn.Write(data); err != nil {
			b.end(id, s, true)
			return
		}
		var ack [4]byte
		binary.BigEndian.PutUint32(ack[:], uint32(len(data)))
		if !b.send(s, id, frameAck, ack[:]) {
			b.end(id, s, false)
			return
		}
	}
}
