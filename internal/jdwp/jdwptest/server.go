// Package jdwptest is a fake ART debugger endpoint for tests.
package jdwptest

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
)

const idSize = 8

// Server answers the commands kun sends. Like ART it accepts one debugger at a time, and
// when that one goes away it clears the breakpoints and resumes the threads.
type Server struct {
	Port int

	mu           sync.Mutex
	Loaded       map[string]uint64 // signature → type id
	Code         map[string][]byte // last redefinition per class
	Swaps        int               // successful RedefineClasses commands
	Refuse       uint16            // error code for RedefineClasses
	Compose      bool              // the process has a Recomposer
	Throws       bool              // loadStateAndCompose… throws
	Deaf         bool              // the main thread does not handle messages
	Hang         bool              // no command is answered any more
	Calls        []string          // invoked methods, "invalidate 5" with the argument
	Statics      map[string]string // "class id field id" → value, set with ClassType.SetValues
	Compositions int               // how many the Recomposer knows
	Sessions     int               // handshakes
	Disposed     int               // sessions closed properly
	Resumed      int               // ThreadReference.Resume calls
	Suspended    bool              // the main thread is
	Breakpoint   bool              // one is set
	conn         net.Conn
	wake         chan struct{}
}

// New starts a server that lives as long as the test.
func New(t testing.TB) *Server {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Port: l.Addr().(*net.TCPAddr).Port, Loaded: map[string]uint64{}, Code: map[string][]byte{}, Statics: map[string]string{}, Compositions: 1, wake: make(chan struct{}, 1)}
	t.Cleanup(func() { l.Close(); s.Kick() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go s.Serve(c)
		}
	}()
	return s
}

// Lock runs f while no command is handled.
func (s *Server) Lock(f func()) { s.mu.Lock(); defer s.mu.Unlock(); f() }

// Kick ends the current connection, as the death of the process does.
func (s *Server) Kick() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn != nil {
		s.conn.Close()
	}
}

// Wake is the main thread handling a message (`dumpsys activity`).
func (s *Server) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

const (
	recomposer = 0x7001
	companion  = 0x7002 // the object
	companionT = 0x7003 // its class
	handler    = 0x7004
	mainThread = 0x7005
	exception  = 0x7006
	exceptionT = 0x7007
	flow       = 0x7010 // _runningRecomposers
	set        = 0x7011 // its value
	infos      = 0x7012 // as an array
	info       = 0x7013
	instance   = 0x7014 // the Recomposer
	list       = 0x7015 // _knownCompositions
	array      = 0x7016 // as an array
	anyT       = 0x7020 // the class of all those
	superT     = 0x7021 // and its superclass
	breakpoint = 77
)

func id(v uint64) []byte  { return binary.BigEndian.AppendUint64(nil, v) }
func u32(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }
func str(s string) []byte { return append(u32(uint32(len(s))), s...) }
func cat(p ...[]byte) (b []byte) {
	for _, x := range p {
		b = append(b, x...)
	}
	return
}

// Serve is the process's side of a connection.
func (s *Server) Serve(c net.Conn) {
	defer c.Close()
	hs := make([]byte, 14)
	if _, err := io.ReadFull(c, hs); err != nil {
		return
	}
	s.mu.Lock()
	if s.conn != nil { // another debugger is attached
		s.mu.Unlock()
		return
	}
	s.conn = c
	s.Sessions++
	s.mu.Unlock()
	done := make(chan struct{})
	defer func() {
		close(done)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.conn, s.Suspended, s.Breakpoint = nil, false, false
	}()
	c.Write(hs)
	var wmu sync.Mutex
	send := func(id uint32, flags byte, code uint16, body []byte) {
		wmu.Lock()
		defer wmu.Unlock()
		p := cat(u32(uint32(11+len(body))), u32(id), []byte{flags}, binary.BigEndian.AppendUint16(nil, code), body)
		// in pieces: TCP does not keep packets together
		for len(p) > 0 {
			n := min(len(p), 7)
			c.Write(p[:n])
			p = p[n:]
		}
	}
	event := func(policy, kind byte, request uint32, rest []byte) {
		send(900, 0, 64<<8|100, cat([]byte{policy}, u32(1), []byte{kind}, u32(request), rest))
	}
	// an unrelated event before anything else (VM_START), as ART sends one
	event(0, 90, 0, id(mainThread))
	go func() {
		for {
			select {
			case <-done:
				return
			case <-s.wake:
			}
			s.mu.Lock()
			hit := s.Breakpoint && !s.Deaf && s.conn == c
			if hit {
				s.Breakpoint, s.Suspended = false, true
			}
			s.mu.Unlock()
			if hit {
				event(1, 2, breakpoint, id(mainThread))
			}
		}
	}()
	for {
		var h [11]byte
		if _, err := io.ReadFull(c, h[:]); err != nil {
			return
		}
		body := make([]byte, binary.BigEndian.Uint32(h[:])-11)
		if _, err := io.ReadFull(c, body); err != nil {
			return
		}
		rid := binary.BigEndian.Uint32(h[4:])
		out, code, hang := s.handle(int(h[9])<<8|int(h[10]), body)
		if !hang {
			send(rid, 0x80, code, out)
		}
	}
}

func (s *Server) handle(cmd int, b []byte) (out []byte, code uint16, hang bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Hang {
		return nil, 0, true
	}
	next := func(n int) uint64 {
		var v uint64
		for _, x := range b[:n] {
			v = v<<8 | uint64(x)
		}
		b = b[n:]
		return v
	}
	ret := func(b ...[]byte) ([]byte, uint16, bool) { return cat(b...), 0, false }
	fail := func(code uint16) ([]byte, uint16, bool) { return nil, code, false }
	object := func(v uint64) []byte { return cat([]byte{'L'}, id(v)) }
	switch cmd {
	case 1<<8 | 7: // IDSizes
		return ret(u32(idSize), u32(idSize), u32(idSize), u32(idSize), u32(idSize))
	case 1<<8 | 6: // Dispose
		s.Disposed++
		s.Suspended, s.Breakpoint = false, false
	case 1<<8 | 9: // Resume
		s.Suspended = false
	case 1<<8 | 2: // ClassesBySignature
		sig := string(b[4:])
		v := s.Loaded[sig]
		if s.Compose && sig == "Landroidx/compose/runtime/Recomposer;" {
			v = recomposer
		}
		if sig == "Landroid/os/Handler;" {
			v = handler
		}
		if v == 0 {
			return ret(u32(0))
		}
		return ret(u32(1), []byte{1}, id(v), u32(7))
	case 1<<8 | 11: // CreateString
		return ret(id(0x99))
	case 1<<8 | 18: // RedefineClasses
		if s.Refuse != 0 {
			return fail(s.Refuse)
		}
		for n := next(4); n > 0; n-- {
			cls := next(8)
			size := int(next(4))
			for sig, v := range s.Loaded {
				if v == cls {
					s.Code[sig] = append([]byte(nil), b[:size]...)
				}
			}
			b = b[size:]
		}
		s.Swaps++
	case 1<<8 | 4: // AllThreads
		return ret(u32(2), id(1), id(mainThread))
	case 11<<8 | 1: // ThreadReference.Name
		if next(8) == mainThread {
			return ret(str("main"))
		}
		return ret(str("Binder:1"))
	case 2<<8 | 4: // Fields
		return ret(u32(5), id(1), str("x"), str("I"), u32(0), id(2), str("Companion"), str("L;"), u32(0),
			id(3), str("_runningRecomposers"), str("L;"), u32(0), id(4), str("this$0"), str("L;"), u32(0), id(5), str("_knownCompositions"), str("L;"), u32(0))
	case 2<<8 | 6, 9<<8 | 2: // GetValues
		next(8)
		next(4)
		switch next(8) {
		case 2:
			return ret(u32(1), object(companion))
		case 3:
			return ret(u32(1), object(flow))
		case 4:
			return ret(u32(1), object(instance))
		case 5:
			return ret(u32(1), object(list))
		}
		return fail(35)
	case 9<<8 | 1: // ObjectReference.ReferenceType
		switch next(8) {
		case exception:
			return ret([]byte{1}, id(exceptionT))
		case companion:
			return ret([]byte{1}, id(companionT))
		}
		return ret([]byte{1}, id(anyT))
	case 3<<8 | 1: // Superclass
		if next(8) == anyT {
			return ret(id(superT))
		}
		return ret(id(0))
	case 3<<8 | 2: // ClassType.SetValues
		cls := next(8)
		next(4)
		s.Statics[fmt.Sprintf("%d %d", cls, next(8))] = fmt.Sprintf("%x", b)
	case 2<<8 | 1: // Signature
		return ret(str("Ljava/lang/IllegalStateException;"))
	case 2<<8 | 5: // Methods
		method := func(n uint64, name, sig string) []byte { return cat(id(n), str(name), str(sig), u32(1)) }
		switch next(8) {
		case handler:
			return ret(u32(1), method(9, "dispatchMessage", "(Landroid/os/Message;)V"))
		case companionT:
			return ret(u32(4), method(10, "access$x", "()V"), method(11, "saveStateAndDisposeForHotReload$runtime", "()Ljava/lang/Object;"),
				method(12, "loadStateAndComposeForHotReload$runtime", "(Ljava/lang/Object;)V"), method(13, "invalidateGroupsWithKey$runtime", "(I)V"))
		case superT:
			return ret(u32(2), method(14, "toArray", "()[Ljava/lang/Object;"), method(15, "invalidateAll", "()V"))
		}
		return ret(u32(2), method(16, "getValue", "()Ljava/lang/Object;"), method(17, "convert", "(J)J"))
	case 13<<8 | 1: // ArrayReference.Length
		if next(8) == infos {
			return ret(u32(1))
		}
		return ret(u32(uint32(s.Compositions)))
	case 13<<8 | 2: // ArrayReference.GetValues
		out := []byte{'L'}
		if next(8) == infos {
			return ret(out, u32(1), object(info))
		}
		out = append(out, u32(uint32(s.Compositions))...)
		for i := range s.Compositions {
			out = append(out, object(uint64(0x8000+i))...)
		}
		return ret(out)
	case 15<<8 | 1: // EventRequest.Set
		s.Breakpoint = true
		return ret(u32(breakpoint))
	case 15<<8 | 2:
		s.Breakpoint = false
	case 11<<8 | 3:
		s.Resumed++
		s.Suspended = false
	case 3<<8 | 3: // ClassType.InvokeMethod
		if !s.Suspended {
			return fail(10)
		}
		next(8)
		next(8)
		next(8)
		next(4)
		next(1)
		s.Calls = append(s.Calls, "convert")
		return ret([]byte{'J'}, id(next(8)+1), object(0))
	case 9<<8 | 6: // ObjectReference.InvokeMethod
		if !s.Suspended {
			return fail(10) // INVALID_THREAD, or not suspended by an event
		}
		if binary.BigEndian.Uint32(b[len(b)-4:]) != 1 {
			return fail(103) // must be single-threaded
		}
		obj := next(8)
		next(8)
		next(8)
		switch next(8) {
		case 11:
			s.Calls = append(s.Calls, "save")
			return ret(object(0x55), object(0))
		case 12:
			s.Calls = append(s.Calls, "load")
			if s.Throws {
				return ret([]byte{'V'}, object(exception))
			}
			if next(4) != 1 || next(1) != 'L' || next(8) != 0x55 {
				return fail(103)
			}
			return ret([]byte{'V'}, object(0))
		case 13:
			next(5)
			s.Calls = append(s.Calls, fmt.Sprintf("invalidate %d", int32(next(4))))
			return ret([]byte{'V'}, object(0))
		case 14:
			if obj == set {
				return ret(object(infos), object(0))
			}
			return ret(object(array), object(0))
		case 15:
			s.Calls = append(s.Calls, "refresh")
			return ret([]byte{'V'}, object(0))
		case 16:
			return ret(object(set), object(0))
		}
		return fail(23)
	}
	return ret()
}

// Attach is another debugger.
func (s *Server) Attach(t testing.TB) io.Closer {
	c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", s.Port))
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprint(c, "JDWP-Handshake")
	if _, err := io.ReadFull(c, make([]byte, 14)); err != nil {
		t.Fatal(err)
	}
	return c
}
