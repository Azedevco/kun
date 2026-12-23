package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Azedevco/kun/internal/guard"
	"github.com/Azedevco/kun/internal/hot"
)

// ErrRunning means that another kun serves this project.
var ErrRunning = errors.New("a kun session is already running for this project (use `kun apply`, `status` or `quit`)")

// ErrNoSession means that no kun runs for the project.
var ErrNoSession = errors.New("no kun session is running for this project (start one with `kun`)")

// the kernels allow 103 (macOS) to 107 bytes
const maxSocketPath = 100

func socketPath(root string) (string, error) {
	w, err := hot.WorkDir(root)
	if err != nil || len(w)+len(".sock") <= maxSocketPath {
		return w + ".sock", err
	}
	dir, err := shortDir()
	return filepath.Join(dir, filepath.Base(w)+".sock"), err
}

// listen claims the project: one session per project, found through a unix socket.
func listen(root string) (net.Listener, func(), error) {
	path, err := socketPath(root)
	if err != nil {
		return nil, nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, nil, err
	}
	release, ok, err := tryLock(path + ".lock")
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		return nil, nil, ErrRunning
	}
	if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
		c.Close()
		release()
		return nil, nil, ErrRunning
	}
	_ = os.Remove(path) // left by a killed session
	l, err := net.Listen("unix", path)
	if err != nil {
		release()
		return nil, nil, err
	}
	_ = os.Chmod(path, 0o600)
	return l, func() { l.Close(); release() }, nil
}

// client is one control connection. Its writes go through a queue so that a client that
// stopped reading cannot stall the session; such a client is dropped.
type client struct {
	conn net.Conn
	mu   sync.Mutex
	q    chan []byte
	gone bool
	wg   sync.WaitGroup // replies still owed
}

func (c *client) put(p payload) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gone {
		return
	}
	select {
	case c.q <- encode(p):
	default:
		c.gone = true
		close(c.q)
		c.conn.Close()
	}
}

func (c *client) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.gone {
		c.gone = true
		close(c.q)
	}
}

// serve accepts control connections until l is closed.
func (s *Session) serve(ctx context.Context, l net.Listener) {
	for {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		guard.Go(func() {
			c := &client{conn: conn, q: make(chan []byte, 4096)}
			guard.Go(func() {
				defer conn.Close()
				for b := range c.q {
					if _, err := conn.Write(b); err != nil {
						return
					}
				}
			})
			defer c.close()
			defer s.bus.remove(c)
			s.readCommands(ctx, newScanner(conn), c)
			// the client may have finished writing but still waits for a reply
			s.waitReplies(ctx, c)
		})
	}
}

// Call sends one command to the running session of the project and waits for its reply.
func Call(ctx context.Context, root, cmd string) ([]byte, *Reply, error) {
	path, err := socketPath(root)
	if err != nil {
		return nil, nil, err
	}
	conn, err := net.Dial("unix", path)
	if err != nil {
		return nil, nil, ErrNoSession
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if _, err := fmt.Fprintf(conn, `{"cmd":%q,"id":1}`+"\n", cmd); err != nil {
		return nil, nil, err
	}
	sc := newScanner(conn)
	for sc.Scan() {
		var m struct {
			Event string `json:"event"`
			Reply
		}
		if json.Unmarshal(sc.Bytes(), &m) == nil && m.Event == "reply" {
			return append([]byte(nil), sc.Bytes()...), &m.Reply, nil
		}
	}
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	return nil, nil, errors.New("the session ended before it answered")
}

// Reply is the answer to a control command.
type Reply struct {
	OK     bool        `json:"ok"`
	Error  string      `json:"error"`
	Result *hot.Result `json:"result"`
	Status *statusInfo `json:"status"`
}
