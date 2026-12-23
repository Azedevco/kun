package hot

import (
	"context"
	"strings"

	"github.com/Azedevco/kun/internal/dex"
)

// once knows which code of the installed APK computed values that stay: a new version of it
// is swapped in without an error, and the app goes on with the old values.
//
// It is made once per install. That is enough, because every change of a method in inits
// ends in a new install: what they call cannot change without one.
type once struct {
	classes map[string]*dex.Class
	subs    map[string][]*dex.Class // direct subclasses and implementations
	// methods that run while a class is initialized, or in what it hands to `lazy` and the like
	inits map[string]bool
	// methods that run while an object is made, or in something that keeps their result:
	// how long it lives is not known
	objects map[string]bool
}

func newOnce(classes []dex.Class) *once {
	o := &once{classes: map[string]*dex.Class{}, subs: map[string][]*dex.Class{}}
	for i := range classes {
		c := &classes[i]
		o.classes[c.Sig] = c
		for _, s := range append([]string{c.Super}, c.Interfaces...) {
			o.subs[s] = append(o.subs[s], c)
		}
	}
	inits, objects := o.search(), o.search()
	for i := range classes {
		c := &classes[i]
		// they only hold composable lambdas
		single := strings.Contains(c.Sig, "/ComposableSingletons$") || strings.HasPrefix(c.Sig, "LComposableSingletons$")
		for j := range c.Methods {
			m := &c.Methods[j]
			switch {
			case m.Name == "<clinit>" && !single:
				inits.add(c, m)
			case m.Name == "<init>" && !function(c):
				objects.add(c, m)
			default:
				for _, call := range m.Calls {
					if o.classes[call.Owner] == nil && keeps(call.Owner) {
						for _, t := range call.Args {
							objects.run(t)
						}
					}
				}
			}
		}
	}
	inits.finish()
	for _, t := range inits.handed {
		objects.run(t)
	}
	objects.finish()
	o.inits, o.objects = inits.seen, objects.seen
	return o
}

// search follows calls from some methods to all that may run because of them.
type search struct {
	o     *once
	seen  map[string]bool
	todo  []*dex.Method
	owner []*dex.Class
	made  map[string]bool        // types of the objects that this code has
	open  map[string][]*dex.Call // calls by the declared type, for objects that are found later
	// function objects that went to code which may call them now, later or never
	handed []string
}

func (o *once) search() *search {
	return &search{o: o, seen: map[string]bool{}, made: map[string]bool{}, open: map[string][]*dex.Call{}}
}

func composable(desc string) bool {
	return strings.Contains(desc, "Landroidx/compose/runtime/Composer;")
}

// function reports whether objects of the class are lambdas or references.
func function(c *dex.Class) bool {
	if strings.Contains(c.Sig, "$$ExternalSyntheticLambda") || strings.HasPrefix(c.Super, "Lkotlin/jvm/internal/") ||
		strings.HasPrefix(c.Super, "Lkotlin/coroutines/jvm/internal/") {
		return true
	}
	for _, i := range c.Interfaces {
		if strings.HasPrefix(i, "Lkotlin/jvm/functions/") {
			return true
		}
	}
	return false
}

// keeps: these store what a function given to them returns. `derivedStateOf` does it until
// a state changes.
func keeps(owner string) bool {
	return owner == "Lkotlin/LazyKt;" || strings.HasPrefix(owner, "Lkotlin/LazyKt__") ||
		strings.HasPrefix(owner, "Landroidx/compose/runtime/CompositionLocal") ||
		strings.HasPrefix(owner, "Landroidx/compose/runtime/SnapshotState")
}

func (s *search) add(c *dex.Class, m *dex.Method) {
	k := dex.Key(c.Sig, m.Name, m.Desc)
	if s.seen[k] || composable(m.Desc) { // Compose runs composables again
		return
	}
	s.seen[k] = true
	s.todo, s.owner = append(s.todo, m), append(s.owner, c)
}

// run adds the code of a function object.
func (s *search) run(typ string) {
	c := s.o.classes[typ]
	if c == nil || !function(c) {
		return
	}
	for i := range c.Methods {
		if !strings.HasPrefix(c.Methods[i].Name, "<") {
			s.add(c, &c.Methods[i])
		}
	}
}

func (s *search) finish() {
	for len(s.todo) > 0 {
		n := len(s.todo) - 1
		m, c := s.todo[n], s.owner[n]
		s.todo, s.owner = s.todo[:n], s.owner[:n]
		for _, t := range m.Makes {
			s.make(t)
		}
		for i := range m.Calls {
			s.call(c, &m.Calls[i])
		}
	}
}

// make: from now on calls may mean the methods of this class.
func (s *search) make(typ string) {
	c := s.o.classes[typ]
	if c == nil || s.made[typ] {
		return
	}
	s.made[typ] = true
	for _, t := range s.o.supers(c) {
		for _, call := range s.open[t] {
			s.dispatch(c, call)
		}
	}
}

func (s *search) call(from *dex.Class, call *dex.Call) {
	if c := s.o.classes[call.Owner]; c != nil {
		s.dispatch(c, call)
	} else if !strings.HasPrefix(call.Owner, "Landroidx/compose/runtime/internal/") {
		for _, t := range call.Args {
			if keeps(call.Owner) || strings.HasPrefix(call.Owner, "Lkotlin/") && call.Name != "<init>" {
				s.run(t) // sequences, joinToString, …
			} else if c := s.o.classes[t]; c != nil && function(c) && t != from.Sig {
				s.handed = append(s.handed, t)
			}
		}
	}
	if call.Exact {
		return
	}
	s.open[call.Owner] = append(s.open[call.Owner], call)
	for _, c := range s.o.below(call.Owner) {
		if s.made[c.Sig] {
			s.dispatch(c, call)
		}
	}
}

// dispatch adds the method that a call means for an object of class c.
func (s *search) dispatch(c *dex.Class, call *dex.Call) {
	todo := []*dex.Class{c}
	for len(todo) > 0 {
		c := todo[0]
		todo = todo[1:]
		for i := range c.Methods {
			if m := &c.Methods[i]; m.Name == call.Name && m.Desc == call.Desc {
				s.add(c, m)
				return
			}
		}
		for _, t := range append([]string{c.Super}, c.Interfaces...) {
			if x := s.o.classes[t]; x != nil {
				todo = append(todo, x)
			}
		}
	}
}

// supers are the types of an object of class c: of the project, and the first ones outside.
func (o *once) supers(c *dex.Class) []string {
	seen, todo := map[string]bool{}, []string{c.Sig}
	var out []string
	for len(todo) > 0 {
		t := todo[0]
		todo = todo[1:]
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
		if x := o.classes[t]; x != nil {
			todo = append(append(todo, x.Super), x.Interfaces...)
		}
	}
	return out
}

// below are the classes of the project whose objects have a type.
func (o *once) below(typ string) (out []*dex.Class) {
	seen, todo := map[string]bool{}, []string{typ}
	for len(todo) > 0 {
		for _, c := range o.subs[todo[0]] {
			if !seen[c.Sig] {
				seen[c.Sig] = true
				out = append(out, c)
				todo = append(todo, c.Sig)
			}
		}
		todo = todo[1:]
	}
	return out
}

const noteObjects = "values that this code has computed before stay in the objects that hold them; reinstall if you do not see the change"

// changed says what a new version of these methods does not change in a running app.
// reinstall: values that were computed when a class was loaded. note: maybe values in
// objects. The initializers themselves are not looked at.
func (o *once) changed(methods []string) (reinstall, note string) {
	if o == nil {
		return "", ""
	}
	for _, k := range methods {
		owner, rest, _ := strings.Cut(k, "->")
		name, _, _ := strings.Cut(rest, "(")
		if name == "<clinit>" {
			continue
		}
		// D8 moves the code of interfaces for old versions of Android
		alias := strings.TrimSuffix(owner, ";") + "$-CC;->$default$" + name + "(" + owner + strings.TrimPrefix(rest, name+"(")
		if o.inits[k] || o.inits[alias] {
			if name == "<init>" {
				name = ShortName(owner)
			}
			return onceReason(name), ""
		}
		if o.objects[k] || o.objects[alias] {
			note = noteObjects
		}
	}
	return "", note
}

func onceReason(name string) string {
	return "a value that " + name + " computes was computed only once, when a class was loaded"
}

// compiled compares classes with those of the APK. The process may run something in
// between, but nothing that would have computed other values: see once.
func (o *once) compiled(ctx context.Context, classes []Class, base func(context.Context, string) ([]byte, error)) (reinstall, note string, err error) {
	if o == nil {
		return "", "", nil
	}
	var methods []string
	for _, c := range classes {
		if !c.Changed || strings.Contains(c.Sig, "ComposableSingletons$") {
			continue
		}
		b, err := base(ctx, c.Sig)
		if err != nil {
			return "", "", err
		}
		old, err := dex.Code(b)
		if err != nil {
			return "", "", err
		}
		now, err := dex.Code(c.Dex)
		if err != nil {
			return "", "", err
		}
		sums := map[string][32]byte{}
		for _, x := range old {
			for _, m := range x.Methods {
				sums[dex.Key(x.Sig, m.Name, m.Desc)] = m.Sum
			}
		}
		for _, x := range now {
			for _, m := range x.Methods {
				k := dex.Key(x.Sig, m.Name, m.Desc)
				if sums[k] == m.Sum {
					continue
				}
				if m.Name == "<clinit>" {
					return "a value of " + ShortName(x.Sig) + " is computed only once, when its class is loaded", "", nil
				}
				methods = append(methods, k)
			}
		}
	}
	reinstall, note = o.changed(methods)
	return reinstall, note, nil
}
