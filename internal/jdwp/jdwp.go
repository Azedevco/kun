// Package jdwp is the part of the Java Debug Wire Protocol that hot reload needs: replace
// the code of loaded classes (jdwp.go), and call Compose's hot-reload hooks on the main
// thread (app.go).
package jdwp

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

const (
	handshake  = "JDWP-Handshake"
	cmdTimeout = 10 * time.Second
	maxPacket  = 64 << 20
	composite  = 64<<8 | 100 // Event.Composite: command set and command in the "error" field
)

// Error is an error code from the VM.
type Error struct {
	What string
	Code uint16
}

func (e *Error) Error() string { return e.What + ": " + ErrorText(e.Code) }

// Structural reports whether ART refused the new shape of a class (JVMTI errors 60-71):
// only a reinstall helps.
func (e *Error) Structural() bool { return e.Code >= 60 && e.Code <= 71 }

// ErrorText names the error codes a redefinition can produce.
func ErrorText(code uint16) string {
	switch code {
	case 60:
		return "INVALID_CLASS_FORMAT"
	case 61:
		return "CIRCULAR_CLASS_DEFINITION"
	case 62:
		return "FAILS_VERIFICATION"
	case 63:
		return "method added (ADD_METHOD_NOT_IMPLEMENTED)"
	case 64:
		return "field added or removed (SCHEMA_CHANGE_NOT_IMPLEMENTED)"
	case 66:
		return "superclass or interfaces changed (HIERARCHY_CHANGE_NOT_IMPLEMENTED)"
	case 67:
		return "method removed (DELETE_METHOD_NOT_IMPLEMENTED)"
	case 68:
		return "UNSUPPORTED_VERSION"
	case 69:
		return "NAMES_DONT_MATCH"
	case 70:
		return "class modifiers changed (CLASS_MODIFIERS_CHANGE_NOT_IMPLEMENTED)"
	case 71:
		return "method modifiers changed (METHOD_MODIFIERS_CHANGE_NOT_IMPLEMENTED)"
	case 99:
		return "NOT_IMPLEMENTED (is the app debuggable?)"
	case 103:
		return "ILLEGAL_ARGUMENT"
	case 112:
		return "VM_DEAD"
	}
	return fmt.Sprintf("JDWP error %d", code)
}

// ErrLost means that the connection ended: the process died, adb went away, or the app did
// not answer in time. ART then removes the breakpoints and resumes all threads by itself.
var ErrLost = errors.New("the debugger connection was lost")

// ErrSilent is the kind of ErrLost where the process did not answer in time.
var ErrSilent = fmt.Errorf("%w: the app does not answer (is it in the background?)", ErrLost)

// Conn is a debugger connection that can stay open for the life of the process. Commands
// must not overlap; the connection is read all the time, so its end is noticed at once.
type Conn struct {
	c    net.Conn
	idsz int

	mu      sync.Mutex
	next    uint32
	waiting map[uint32]chan packet
	parking bool // somebody waits for a breakpoint
	events  chan []byte
	dead    chan struct{}
	closed  bool
}

type packet struct {
	code uint16
	body []byte
}

// Open connects to a forwarded debugger port. ART accepts one debugger per process.
func Open(addr string) (*Conn, error) {
	c, err := net.DialTimeout("tcp", addr, cmdTimeout)
	if err != nil {
		return nil, err
	}
	return New(c)
}

// New makes a debugger session of a connection to the process.
func New(c net.Conn) (*Conn, error) {
	_ = c.SetDeadline(time.Now().Add(cmdTimeout))
	buf := make([]byte, len(handshake))
	_, err := io.WriteString(c, handshake)
	if err == nil {
		_, err = io.ReadFull(c, buf)
	}
	if err != nil || string(buf) != handshake {
		c.Close()
		return nil, errors.New("no JDWP handshake (another debugger is attached, or the app is not debuggable)")
	}
	_ = c.SetDeadline(time.Time{})
	j := &Conn{c: c, next: 1, waiting: map[uint32]chan packet{}, events: make(chan []byte, 64), dead: make(chan struct{})}
	go j.read()
	body, err := j.cmd(1, 7, nil) // VirtualMachine.IDSizes
	if err != nil {
		j.drop()
		return nil, fmt.Errorf("IDSizes: %w", err)
	}
	r := reader{b: body}
	var sizes [5]uint32
	for i := range sizes {
		sizes[i] = r.u32()
	}
	for _, s := range sizes {
		// ART uses 8 everywhere; one size keeps the rest of this file simple
		if s != sizes[0] || s == 0 || s > 8 {
			j.drop()
			return nil, fmt.Errorf("unsupported JDWP id sizes %v", sizes)
		}
	}
	j.idsz = int(sizes[0])
	return j, nil
}

// Done is closed when the connection has ended.
func (j *Conn) Done() <-chan struct{} { return j.dead }

// Alive reports whether the connection is open.
func (j *Conn) Alive() bool {
	select {
	case <-j.dead:
		return false
	default:
		return true
	}
}

func (j *Conn) drop() {
	j.mu.Lock()
	defer j.mu.Unlock()
	if !j.closed {
		j.closed = true
		close(j.dead)
		j.c.Close()
	}
}

// Close disposes the debugger session: cancels requests and resumes suspended threads.
func (j *Conn) Close() {
	if j.Alive() {
		_, _ = j.cmdT(1, 6, nil, 2*time.Second)
	}
	j.drop()
}

func (j *Conn) read() {
	defer j.drop()
	in := bufio.NewReaderSize(j.c, 1<<14)
	for {
		var h [11]byte
		if _, err := io.ReadFull(in, h[:]); err != nil {
			return
		}
		n := binary.BigEndian.Uint32(h[:])
		if n < 11 || n > maxPacket {
			return
		}
		body := make([]byte, n-11)
		if _, err := io.ReadFull(in, body); err != nil {
			return
		}
		id, code := binary.BigEndian.Uint32(h[4:]), binary.BigEndian.Uint16(h[9:])
		if h[8]&0x80 != 0 {
			j.mu.Lock()
			ch := j.waiting[id]
			delete(j.waiting, id)
			j.mu.Unlock()
			if ch != nil {
				ch <- packet{code, body}
			}
			continue
		}
		if code != composite {
			continue
		}
		j.mu.Lock()
		parking := j.parking
		j.mu.Unlock()
		if parking {
			select {
			case j.events <- body:
				continue
			default:
			}
		}
		if len(body) > 0 && body[0] != 0 {
			// a breakpoint that was given up too early: nobody else would resume the thread
			_, _ = j.send(1, 9, nil) // VirtualMachine.Resume
		}
	}
}

// send writes a command; its reply arrives in the channel.
func (j *Conn) send(set, cmd byte, data []byte) (chan packet, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return nil, ErrLost
	}
	ch := make(chan packet, 1)
	j.waiting[j.next] = ch
	p := make([]byte, 0, 11+len(data))
	p = binary.BigEndian.AppendUint32(p, uint32(11+len(data)))
	p = binary.BigEndian.AppendUint32(p, j.next)
	j.next++
	p = append(p, 0, set, cmd)
	p = append(p, data...)
	_ = j.c.SetWriteDeadline(time.Now().Add(cmdTimeout))
	if _, err := j.c.Write(p); err != nil {
		return nil, ErrLost
	}
	return ch, nil
}

func (j *Conn) cmd(set, cmd byte, data []byte) ([]byte, error) {
	return j.cmdT(set, cmd, data, cmdTimeout)
}

// cmdT sends a command and waits for its reply. A process that does not answer in time (it
// may be frozen in the background) loses the connection: that undoes everything it may
// still do later.
func (j *Conn) cmdT(set, cmd byte, data []byte, timeout time.Duration) ([]byte, error) {
	ch, err := j.send(set, cmd, data)
	if err != nil {
		j.drop()
		return nil, err
	}
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case p := <-ch:
		if p.code != 0 {
			return nil, &Error{fmt.Sprintf("command %d/%d", set, cmd), p.code}
		}
		return p.body, nil
	case <-j.dead:
		select { // the reply may have been the last thing that came
		case p := <-ch:
			if p.code == 0 {
				return p.body, nil
			}
		default:
		}
		return nil, ErrLost
	case <-t.C:
		j.drop()
		return nil, ErrSilent
	}
}

// Class returns the id of a loaded class by signature ("Lcom/x/Foo;"), 0 if not loaded.
func (j *Conn) Class(sig string) (uint64, error) {
	body, err := j.cmd(1, 2, appendStr(nil, sig)) // VirtualMachine.ClassesBySignature
	if err != nil {
		return 0, err
	}
	r := reader{b: body}
	if r.u32() == 0 {
		return 0, nil
	}
	r.u8()
	id := r.id(j.idsz)
	return id, r.err()
}

// ClassDef is new code for a loaded class: a dex with exactly this one class.
type ClassDef struct {
	ID  uint64
	Dex []byte
}

// Redefine replaces the code of loaded classes, all or none. ART takes DEX bytes here
// (not .class files) and wants exactly one class definition per dex.
func (j *Conn) Redefine(classes []ClassDef) error {
	req := binary.BigEndian.AppendUint32(nil, uint32(len(classes)))
	for _, c := range classes {
		req = j.appendID(req, c.ID)
		req = binary.BigEndian.AppendUint32(req, uint32(len(c.Dex)))
		req = append(req, c.Dex...)
	}
	_, err := j.cmdT(1, 18, req, 30*time.Second) // VirtualMachine.RedefineClasses
	var je *Error
	if errors.As(err, &je) {
		je.What = "RedefineClasses"
	}
	return err
}

func (j *Conn) classOf(obj uint64) (uint64, error) {
	body, err := j.cmd(9, 1, j.appendID(nil, obj)) // ObjectReference.ReferenceType
	if err != nil {
		return 0, err
	}
	r := reader{b: body}
	r.u8()
	id := r.id(j.idsz)
	return id, r.err()
}

func (j *Conn) typeName(obj uint64) string {
	cls, err := j.classOf(obj)
	if err != nil {
		return "an exception"
	}
	body, err := j.cmd(2, 1, j.appendID(nil, cls)) // ReferenceType.Signature
	if err != nil {
		return "an exception"
	}
	r := reader{b: body}
	return strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(r.str(), "L"), ";"), "/", ".")
}

// method finds a method by name, also mangled ("foo$runtime"), and optional signature.
func (j *Conn) method(cls uint64, name, sig string) (uint64, error) {
	body, err := j.cmd(2, 5, j.appendID(nil, cls)) // ReferenceType.Methods
	if err != nil {
		return 0, err
	}
	r := reader{b: body}
	for n := r.u32(); n > 0 && !r.bad; n-- {
		id, m, s := r.id(j.idsz), r.str(), r.str()
		r.u32()
		if !r.bad && (m == name || strings.HasPrefix(m, name+"$")) && (sig == "" || s == sig) {
			return id, nil
		}
	}
	return 0, fmt.Errorf("no method %s (unsupported Compose version?)", name)
}

func (j *Conn) field(cls uint64, name string) (uint64, error) {
	body, err := j.cmd(2, 4, j.appendID(nil, cls)) // ReferenceType.Fields
	if err != nil {
		return 0, err
	}
	r := reader{b: body}
	for n := r.u32(); n > 0 && !r.bad; n-- {
		id, f := r.id(j.idsz), r.str()
		r.str()
		r.u32()
		if !r.bad && f == name {
			return id, nil
		}
	}
	return 0, fmt.Errorf("no field %s", name)
}

func (j *Conn) mainThread() (uint64, error) {
	body, err := j.cmd(1, 4, nil) // VirtualMachine.AllThreads
	if err != nil {
		return 0, err
	}
	r := reader{b: body}
	for n := r.u32(); n > 0 && !r.bad; n-- {
		t := r.id(j.idsz)
		nb, err := j.cmd(11, 1, j.appendID(nil, t)) // ThreadReference.Name
		if err != nil {
			continue // the thread ended meanwhile
		}
		nr := reader{b: nb}
		if nr.str() == "main" {
			return t, nil
		}
	}
	return 0, errors.New("no main thread")
}

func (j *Conn) appendID(b []byte, v uint64) []byte {
	for i := j.idsz - 1; i >= 0; i-- {
		b = append(b, byte(v>>(8*i)))
	}
	return b
}

func appendStr(b []byte, s string) []byte {
	b = binary.BigEndian.AppendUint32(b, uint32(len(s)))
	return append(b, s...)
}

// reader decodes a packet body; reading past the end sets bad instead of panicking.
type reader struct {
	b   []byte
	bad bool
}

func (r *reader) take(n int) []byte {
	if n < 0 || n > len(r.b) {
		r.bad = true
		r.b = nil
		return nil
	}
	s := r.b[:n]
	r.b = r.b[n:]
	return s
}

func (r *reader) id(n int) (v uint64) {
	for _, c := range r.take(n) {
		v = v<<8 | uint64(c)
	}
	return
}
func (r *reader) u8() byte    { return byte(r.id(1)) }
func (r *reader) u32() uint32 { return uint32(r.id(4)) }
func (r *reader) str() string { return string(r.take(int(r.u32()))) }
func (r *reader) err() error {
	if r.bad {
		return errors.New("truncated JDWP packet")
	}
	return nil
}
