package jdwp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrNotCompose means the process has no Compose runtime: nothing to re-render.
var ErrNotCompose = errors.New("not a Compose app")

// App is the debugged process of an Android app. It remembers the ids that every push
// needs, so that a push is only the real work.
type App struct {
	J *Conn

	main, handler, dispatch uint64
	classes                 map[string]uint64
	methods                 map[string]uint64 // "class id name signature"
	fields                  map[string]uint64
	parked                  bool

	// Compose; 0 until its Recomposer is loaded
	recomposer, companion, companionClass uint64
	save, load, invalidate                uint64
}

// Attach prepares pushes to the process of a connection.
func Attach(j *Conn) (*App, error) {
	a := &App{J: j, classes: map[string]uint64{}, methods: map[string]uint64{}, fields: map[string]uint64{}}
	var err error
	if a.main, err = j.mainThread(); err != nil {
		return nil, err
	}
	if a.handler, err = j.Class("Landroid/os/Handler;"); err != nil {
		return nil, err
	}
	a.dispatch, err = j.method(a.handler, "dispatchMessage", "(Landroid/os/Message;)V")
	return a, err
}

// Class is Conn.Class with a memory for loaded classes.
func (a *App) Class(sig string) (uint64, error) {
	if id := a.classes[sig]; id != 0 {
		return id, nil
	}
	id, err := a.J.Class(sig)
	if id != 0 {
		a.classes[sig] = id
	}
	return id, err
}

// Compose finds the hot-reload hooks of the Compose runtime.
func (a *App) Compose() error {
	if a.invalidate != 0 {
		return nil
	}
	j := a.J
	rec, err := a.Class("Landroidx/compose/runtime/Recomposer;")
	if err != nil {
		return err
	}
	if rec == 0 {
		return ErrNotCompose
	}
	v, err := a.static(rec, "Companion")
	if err != nil {
		return err
	}
	if v.V == 0 {
		return errors.New("Recomposer.Companion is not initialised")
	}
	cls, err := j.classOf(v.V)
	if err != nil {
		return err
	}
	// internal functions: Kotlin mangles the names ("…ForHotReload$runtime_release")
	if a.save, err = j.method(cls, "saveStateAndDisposeForHotReload", ""); err != nil {
		return err
	}
	if a.load, err = j.method(cls, "loadStateAndComposeForHotReload", ""); err != nil {
		return err
	}
	inval, err := j.method(cls, "invalidateGroupsWithKey", "(I)V")
	if err != nil {
		return err
	}
	a.recomposer, a.companion, a.companionClass, a.invalidate = rec, v.V, cls, inval
	return nil
}

// Park stops the main thread between two messages. JDWP can only invoke methods on a thread
// that an event suspended, so a one-shot breakpoint goes on Handler.dispatchMessage (main
// thread only) and wake makes the idle main looper handle a message. wake should run
// `dumpsys activity <component>`: ActivityThread handles DUMP_ACTIVITY on the main thread
// and it is read-only. (`am send-trim-memory` fires only once per trim level, so a second
// apply would never wake the thread.) dumpsys blocks until the main thread runs again, so
// wake must not wait for it. It is called again, with the number of the attempt, when
// nothing happens.
//
// Call Resume after a success.
func (a *App) Park(wake func(attempt int)) error {
	j := a.J
	j.mu.Lock()
	j.parking = true
	j.mu.Unlock()
	defer func() {
		j.mu.Lock()
		j.parking = false
		j.mu.Unlock()
	}()
	for len(j.events) > 0 {
		<-j.events
	}
	// EventRequest.Set: BREAKPOINT, suspend EVENT_THREAD, LocationOnly + ThreadOnly + Count(1)
	req := []byte{2, 1, 0, 0, 0, 3}
	req = append(req, 7, 1) // LocationOnly, TypeTag.CLASS
	req = j.appendID(req, a.handler)
	req = j.appendID(req, a.dispatch)
	req = binary.BigEndian.AppendUint64(req, 0)
	req = append(req, 3) // ThreadOnly
	req = j.appendID(req, a.main)
	req = append(req, 1, 0, 0, 0, 1) // Count 1
	body, err := j.cmd(15, 1, req)
	if err != nil {
		return fmt.Errorf("breakpoint: %w", err)
	}
	r := reader{b: body}
	bp := r.u32()
	hit := func(b []byte) bool {
		r := reader{b: b}
		r.u8() // suspend policy
		if r.u32() == 0 {
			return false
		}
		// only the first event is checked: other kinds have other layouts, we asked for one
		kind, req := r.u8(), r.u32()
		return !r.bad && kind == 2 && req == bp
	}
	wait := func(d time.Duration) bool {
		t := time.NewTimer(d)
		defer t.Stop()
		for {
			select {
			case b := <-j.events:
				if hit(b) {
					return true
				}
			case <-j.dead:
				return false
			case <-t.C:
				return false
			}
		}
	}
	for i, d := range []time.Duration{500 * time.Millisecond, time.Second, 2500 * time.Millisecond} {
		wake(i)
		if wait(d) {
			a.parked = true
			break
		}
	}
	// the request is gone after its hit, but not in every version of ART
	if _, err := j.cmd(15, 2, binary.BigEndian.AppendUint32([]byte{2}, bp)); err != nil && !a.parked {
		return err
	}
	if !a.parked && wait(50*time.Millisecond) {
		a.parked = true // in the last moment
	}
	if !a.parked {
		return errors.New("the main thread did not wake up")
	}
	return nil
}

// Resume lets a parked main thread go on.
func (a *App) Resume() {
	if a.parked {
		a.parked = false
		_, _ = a.J.cmd(11, 3, a.J.appendID(nil, a.main)) // ThreadReference.Resume
	}
}

// Rebuild composes everything anew, the way Live Edit does it. `remember` state inside the
// compositions is reset; rememberSaveable and ViewModels live. The main thread is parked.
func (a *App) Rebuild() error {
	token, err := a.invoke(a.companion, a.companionClass, a.save)
	if err != nil {
		return fmt.Errorf("saveStateAndDisposeForHotReload: %w", err)
	}
	if token.V != 0 { // nothing in the app refers to it
		_, _ = a.J.cmd(9, 7, a.J.appendID(nil, token.V)) // ObjectReference.DisableCollection
		defer func() { _, _ = a.J.cmd(9, 8, a.J.appendID(nil, token.V)) }()
	}
	if _, err = a.invoke(a.companion, a.companionClass, a.load, token); err != nil {
		return fmt.Errorf("loadStateAndComposeForHotReload: %w", err)
	}
	return nil
}

// Invalidate throws away the content of all groups with these keys and composes it again;
// `remember` state outside of them lives. The main thread is parked.
func (a *App) Invalidate(keys []int32) error {
	for _, k := range keys {
		if _, err := a.invoke(a.companion, a.companionClass, a.invalidate, Value{'I', uint64(uint32(k))}); err != nil {
			return fmt.Errorf("invalidateGroupsWithKey: %w", err)
		}
	}
	return nil
}

// Refresh runs every composable of the app again and keeps all `remember` state: it calls
// ControlledComposition.invalidateAll() on each composition. The main thread is parked.
func (a *App) Refresh() error {
	all, err := a.compositions()
	if err != nil {
		return err
	}
	for _, c := range all {
		if _, err := a.call(c, "invalidateAll", "()V"); err != nil {
			return fmt.Errorf("invalidateAll: %w", err)
		}
	}
	return nil
}

func (a *App) compositions() (out []uint64, err error) {
	// Recomposer._runningRecomposers: MutableStateFlow<Set<RecomposerInfoImpl>>
	flow, err := a.static(a.recomposer, "_runningRecomposers")
	if err != nil {
		return nil, err
	}
	set, err := a.call(flow.V, "getValue", "()Ljava/lang/Object;")
	if err != nil {
		return nil, err
	}
	infos, err := a.elements(set.V)
	if err != nil {
		return nil, err
	}
	for _, i := range infos {
		r, err := a.field(i, "this$0")
		if err != nil {
			return nil, err
		}
		list, err := a.field(r.V, "_knownCompositions")
		if err != nil {
			if list, err = a.field(r.V, "knownCompositions"); err != nil {
				return nil, err
			}
		}
		l, err := a.elements(list.V)
		if err != nil {
			return nil, err
		}
		out = append(out, l...)
	}
	return out, nil
}

// elements of a java.util.Collection.
func (a *App) elements(coll uint64) ([]uint64, error) {
	arr, err := a.call(coll, "toArray", "()[Ljava/lang/Object;")
	if err != nil {
		return nil, err
	}
	if arr.V == 0 {
		return nil, nil
	}
	body, err := a.J.cmd(13, 1, a.J.appendID(nil, arr.V)) // ArrayReference.Length
	if err != nil {
		return nil, err
	}
	n := (&reader{b: body}).u32()
	if n == 0 {
		return nil, nil
	}
	req := binary.BigEndian.AppendUint32(a.J.appendID(nil, arr.V), 0)
	if body, err = a.J.cmd(13, 2, binary.BigEndian.AppendUint32(req, n)); err != nil { // ArrayReference.GetValues
		return nil, err
	}
	r := reader{b: body}
	r.u8()
	var out []uint64
	for n = r.u32(); n > 0 && !r.bad; n-- {
		if v := r.value(a.J.idsz); v.V != 0 {
			out = append(out, v.V)
		}
	}
	return out, r.err()
}

// ---- values, methods and fields --------------------------------------------------------

// Value is a tagged JDWP value: the first letter of its descriptor and its bits.
type Value struct {
	Tag byte
	V   uint64
}

func (r *reader) value(idsz int) Value {
	t := r.u8()
	return Value{t, r.id(size(t, idsz))}
}

func size(tag byte, idsz int) int {
	switch tag {
	case 'V':
		return 0
	case 'B', 'Z':
		return 1
	case 'S', 'C':
		return 2
	case 'I', 'F':
		return 4
	case 'J', 'D':
		return 8
	}
	return idsz
}

func (a *App) append(b []byte, v Value) []byte {
	for i := size(v.Tag, a.J.idsz) - 1; i >= 0; i-- {
		b = append(b, byte(v.V>>(8*i)))
	}
	return b
}

func (a *App) invocation(b []byte, args []Value) []byte {
	b = binary.BigEndian.AppendUint32(b, uint32(len(args)))
	for _, v := range args {
		b = a.append(append(b, v.Tag), v)
	}
	// INVOKE_SINGLE_THREADED: the other threads run. Without it the VM resumes all threads
	// for the call and suspends all of them afterwards.
	return binary.BigEndian.AppendUint32(b, 1)
}

func (a *App) returned(body []byte) (Value, error) {
	r := reader{b: body}
	v := r.value(a.J.idsz)
	if exc := r.value(a.J.idsz); exc.V != 0 {
		return v, fmt.Errorf("threw %s", a.J.typeName(exc.V))
	}
	return v, r.err()
}

// invoke calls a method of obj on the parked main thread.
func (a *App) invoke(obj, cls, method uint64, args ...Value) (Value, error) {
	req := a.J.appendID(nil, obj)
	req = a.J.appendID(req, a.main)
	req = a.J.appendID(req, cls)
	req = a.J.appendID(req, method)
	body, err := a.J.cmdT(9, 6, a.invocation(req, args), 30*time.Second) // ObjectReference.InvokeMethod
	if err != nil {
		return Value{}, err
	}
	return a.returned(body)
}

// CallStatic calls a static method on the parked main thread.
func (a *App) CallStatic(cls uint64, name, sig string, args ...Value) (Value, error) {
	m, _, err := a.method(cls, name, sig)
	if err != nil {
		return Value{}, err
	}
	req := a.J.appendID(nil, cls)
	req = a.J.appendID(req, a.main)
	req = a.J.appendID(req, m)
	body, err := a.J.cmdT(3, 3, a.invocation(req, args), 30*time.Second) // ClassType.InvokeMethod
	if err != nil {
		return Value{}, err
	}
	return a.returned(body)
}

// SetStatic assigns a static field.
func (a *App) SetStatic(cls uint64, name string, v Value) error {
	f, _, err := a.fieldID(cls, name)
	if err != nil {
		return err
	}
	req := a.J.appendID(nil, cls)
	req = binary.BigEndian.AppendUint32(req, 1)
	req = a.append(a.J.appendID(req, f), v)
	_, err = a.J.cmd(3, 2, req) // ClassType.SetValues
	return err
}

// String makes a java.lang.String.
func (a *App) String(s string) (Value, error) {
	body, err := a.J.cmd(1, 11, appendStr(nil, s)) // VirtualMachine.CreateString
	if err != nil {
		return Value{}, err
	}
	r := reader{b: body}
	return Value{'s', r.id(a.J.idsz)}, r.err()
}

// call finds a method by the object's class and calls it.
func (a *App) call(obj uint64, name, sig string) (Value, error) {
	if obj == 0 {
		return Value{}, fmt.Errorf("%s of null", name)
	}
	cls, err := a.J.classOf(obj)
	if err != nil {
		return Value{}, err
	}
	m, in, err := a.method(cls, name, sig)
	if err != nil {
		return Value{}, err
	}
	return a.invoke(obj, in, m)
}

// inherited looks something up in a class and those above it.
func (a *App) inherited(cls uint64, memory map[string]uint64, key string, find func(uint64) (uint64, error)) (id, in uint64, err error) {
	for in = cls; in != 0; {
		k := fmt.Sprint(in, " ", key)
		id, ok := memory[k]
		if !ok {
			var ferr error
			if id, ferr = find(in); ferr != nil {
				if err == nil {
					err = ferr
				}
				if errors.Is(ferr, ErrLost) {
					return 0, 0, ferr
				}
			}
			memory[k] = id
		}
		if id != 0 {
			return id, in, nil
		}
		body, serr := a.J.cmd(3, 1, a.J.appendID(nil, in)) // ClassType.Superclass
		if serr != nil {
			return 0, 0, serr
		}
		in = (&reader{b: body}).id(a.J.idsz)
	}
	if err == nil {
		err = fmt.Errorf("no %s (unsupported Compose version?)", strings.Fields(key)[0])
	}
	return 0, 0, err
}

func (a *App) method(cls uint64, name, sig string) (id, in uint64, err error) {
	return a.inherited(cls, a.methods, name+" "+sig, func(c uint64) (uint64, error) { return a.J.method(c, name, sig) })
}

func (a *App) fieldID(cls uint64, name string) (id, in uint64, err error) {
	return a.inherited(cls, a.fields, name, func(c uint64) (uint64, error) { return a.J.field(c, name) })
}

func (a *App) static(cls uint64, name string) (Value, error) {
	f, err := a.J.field(cls, name)
	if err != nil {
		return Value{}, err
	}
	req := binary.BigEndian.AppendUint32(a.J.appendID(nil, cls), 1)
	return a.first(a.J.cmd(2, 6, a.J.appendID(req, f))) // ReferenceType.GetValues
}

func (a *App) field(obj uint64, name string) (Value, error) {
	cls, err := a.J.classOf(obj)
	if err != nil {
		return Value{}, err
	}
	f, _, err := a.fieldID(cls, name)
	if err != nil {
		return Value{}, err
	}
	req := binary.BigEndian.AppendUint32(a.J.appendID(nil, obj), 1)
	return a.first(a.J.cmd(9, 2, a.J.appendID(req, f))) // ObjectReference.GetValues
}

func (a *App) first(body []byte, err error) (Value, error) {
	if err != nil {
		return Value{}, err
	}
	r := reader{b: body}
	if r.u32() != 1 {
		return Value{}, errors.New("no value")
	}
	return r.value(a.J.idsz), r.err()
}

// Load loads a class by its name with dots, without initializing it, through the class
// loader of a class that is loaded. The main thread is parked.
func (a *App) Load(name string, neighbour uint64) error {
	body, err := a.J.cmd(2, 2, a.J.appendID(nil, neighbour)) // ReferenceType.ClassLoader
	if err != nil {
		return err
	}
	loader := (&reader{b: body}).id(a.J.idsz)
	s, err := a.String(name)
	if err != nil {
		return err
	}
	cls, err := a.J.classOf(loader)
	if err != nil {
		return err
	}
	m, in, err := a.method(cls, "loadClass", "(Ljava/lang/String;)Ljava/lang/Class;")
	if err != nil {
		return err
	}
	_, err = a.invoke(loader, in, m, s)
	return err
}

// Initialized reports whether the static initializer of a class has run.
func (a *App) Initialized(cls uint64) bool {
	body, err := a.J.cmd(2, 9, a.J.appendID(nil, cls)) // ReferenceType.Status
	return err == nil && (&reader{b: body}).u32()&4 != 0
}
