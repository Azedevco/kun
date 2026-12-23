package hot

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"math"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/Azedevco/kun/internal/helper"
	"github.com/Azedevco/kun/internal/jdwp"
	"github.com/Azedevco/kun/internal/project"
)

type static helper.Static

func floatValue(kind byte, s string) (jdwp.Value, error) {
	if kind == 'F' {
		f, err := strconv.ParseFloat(s, 32)
		return jdwp.Value{Tag: 'F', V: uint64(math.Float32bits(float32(f)))}, err
	}
	f, err := strconv.ParseFloat(s, 64)
	return jdwp.Value{Tag: 'D', V: math.Float64bits(f)}, err
}

// live knows exactly which code the app's process runs: the class files, and the source
// text they belong to. With that a changed literal can be patched into the classes without
// compiling, on top of whatever was applied before.
//
// It has its own lock and never waits for the compiler.
type live struct {
	project *project.Project
	module  project.Module

	mu sync.Mutex
	// a refusal is remembered as long as nothing changes
	refused struct {
		epoch int
		now   *code
		why   string
	}
	jvm   *helper.Client
	cache map[string]*source
	extra []string                   // sources outside of the usual directories
	units map[int]helper.DexOptions  // how the classes of each module are dexed
	dirs  []string                   // their class files
	users map[string]map[string]bool // class → classes that mention it
	apk   *code                      // nil: not known
	once  *once                      // what the APK's code computes only once
	run   *code                      // nil: not known
	dexed map[string]bool            // classes whose dex was compared with the APK's
	// patched and not compiled yet
	patched map[string]bool
	pending bool
	set     bool // static fields have other values than the code gave them
	// changes with everything that patch depends on besides the sources
	epoch int
}

// code is a consistent set of sources and the classes made of them. Neither the maps nor
// what is in them is modified after somebody else got them.
type code struct {
	text    map[string]*source // by path; unknownSource: it is not certain which version was used
	classes map[string]*classCode
}

// classCode is a class file. The names are paths without ".class".
type classCode struct {
	name  string
	owner string // path of the source file, "" if unknown
	unit  int
	data  []byte // nil: unknown
	uses  []string
	// real is the compiled class that data continues: the same code, but data can have the
	// source positions of an older version (live.adapt). nil: data was patched.
	real []byte
}

var unknownSource = &source{}

func (c *code) clone() *code {
	return &code{maps.Clone(c.text), maps.Clone(c.classes)}
}

func (c *code) sameText(o *code) bool {
	for p, s := range c.text {
		if t := o.text[p]; t == nil || t.sum != s.sum || s == unknownSource {
			return false
		}
	}
	return len(c.text) == len(o.text)
}

// ---- what runs -------------------------------------------------------------------------

// installed: a new APK was made of these classes. nil if they are not known.
func (l *live) installed(c *code, o *once) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.apk, l.once, l.users = c, o, map[string]map[string]bool{}
	l.restart()
	if c != nil {
		for _, k := range c.classes {
			l.index(k)
		}
	}
}

func (l *live) index(k *classCode) {
	for _, u := range k.uses {
		if l.users[u] == nil {
			l.users[u] = map[string]bool{}
		}
		l.users[u][k.name] = true
	}
}

// restarted: a new process runs the APK's code.
func (l *live) restarted() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.restart()
}

func (l *live) restart() {
	l.epoch++
	l.patched, l.pending, l.set = map[string]bool{}, false, false
	l.run = nil
	if l.apk != nil {
		l.run = l.apk.clone()
	}
}

// settled: the process runs c; classes in kept have the given data instead.
func (l *live) settled(c *code, kept map[string][]byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.epoch++
	l.patched, l.pending = map[string]bool{}, false
	if c == nil {
		l.run = nil
		return
	}
	run := c.clone()
	for name, k := range c.classes {
		if d, ok := kept[name]; ok {
			n := *k
			n.data = d
			run.classes[name] = &n
		} else if l.run != nil {
			if old := l.run.classes[name]; old != nil && old.real != nil && bytes.Equal(old.real, k.data) {
				n := *k
				n.data = old.data
				run.classes[name] = &n
			}
		}
		l.index(k)
	}
	l.run = run
}

// unknown: a push failed in the middle.
func (l *live) unknown() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.epoch++
	l.run = nil
}

// unverified reports whether something runs that was not compiled.
func (l *live) unverified() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.pending
}

func (l *live) patchedClasses() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Sorted(maps.Keys(l.patched))
}

func (l *live) use(jvm *helper.Client) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.jvm = jvm
	l.epoch++
}

// describe says how the classes are dexed and where their files are.
func (l *live) describe(units map[int]helper.DexOptions, dirs, extra []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.units, l.dirs, l.extra = units, dirs, extra
}

func (l *live) checked(names []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.epoch++
	if l.dexed == nil {
		l.dexed = map[string]bool{}
	}
	for _, n := range names {
		l.dexed[n] = true
	}
}

func (l *live) isChecked(name string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.dexed[name]
}

// ---- literal edits ---------------------------------------------------------------------

// more classes than this are not searched for the callers of a changed function
const maxUsers = 200

// patch applies the changed literals of all sources that differ from what runs. why says
// why that is not possible. Both nil and "": there is no difference.
func (l *live) patch(ctx context.Context) (_ *push, why string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := scanSources(l.project, l.module, l.extra, l.cache)
	l.cache = now
	if r := &l.refused; r.why != "" && r.epoch == l.epoch && r.now.sameText(&code{text: now}) {
		return nil, r.why
	}
	p, why := l.tryPatch(ctx, now)
	if ctx.Err() != nil { // that says nothing about these sources
		return nil, ctx.Err().Error()
	}
	l.refused.epoch, l.refused.now, l.refused.why = l.epoch, &code{text: now}, why
	return p, why
}

func (l *live) tryPatch(ctx context.Context, now map[string]*source) (_ *push, why string) {
	switch {
	case l.jvm == nil:
		return nil, "the compiler process is not ready yet"
	case !l.jvm.Alive():
		return nil, "the compiler process ended"
	case l.run == nil:
		return nil, "it is not known yet which code runs"
	}
	var changed []string
	for p, s := range now {
		if old := l.run.text[p]; old == nil {
			return nil, filepath.Base(p) + " is new"
		} else if old == unknownSource {
			return nil, "it is not certain which version of " + filepath.Base(p) + " runs"
		} else if old.sum != s.sum {
			if !strings.HasSuffix(p, ".kt") {
				return nil, filepath.Base(p) + " is Java"
			}
			changed = append(changed, p)
		}
	}
	for p := range l.run.text {
		if now[p] == nil {
			return nil, filepath.Base(p) + " was deleted"
		}
	}
	if len(changed) == 0 {
		return nil, ""
	}
	if len(changed) > 10 {
		return nil, fmt.Sprintf("%d files changed", len(changed))
	}
	sort.Strings(changed)
	owned := map[string][]*classCode{}
	for _, k := range l.run.classes {
		owned[k.owner] = append(owned[k.owner], k)
	}
	byUnit := map[int][]helper.LiteralFile{}
	for _, p := range changed {
		name := filepath.Base(p)
		if now[p].multifile || l.run.text[p].multifile {
			return nil, name + " is part of a multi-file class"
		}
		for o, s := range now {
			if o != p && s.pkg == now[p].pkg && filepath.Base(o) == name {
				return nil, "the package has two files named " + name
			}
		}
		k := owned[p]
		if len(k) == 0 {
			return nil, name + " has no classes that are known"
		}
		sort.Slice(k, func(i, j int) bool { return k[i].name < k[j].name })
		f := helper.LiteralFile{Before: l.run.text[p].text, After: now[p].text}
		for _, c := range k {
			if c.data == nil || c.unit != k[0].unit {
				return nil, "it is not known which code of " + name + " runs"
			}
			f.Classes = append(f.Classes, helper.ClassFile{Name: c.name, Data: c.data})
		}
		byUnit[k[0].unit] = append(byUnit[k[0].unit], f)
	}
	var consts []string
	for _, s := range now {
		consts = append(consts, s.consts...)
	}
	slices.Sort(consts)
	consts = slices.Compact(consts)
	p := &push{}
	next := map[string]*classCode{}
	for _, u := range slices.Sorted(maps.Keys(byUnit)) {
		in := map[string]bool{}
		for _, f := range byUnit[u] {
			for _, c := range f.Classes {
				in[c.Name] = true
			}
		}
		users, all := l.usersOf(in)
		r, refused, err := l.jvm.Literal(ctx, l.units[u], l.dirs, consts, byUnit[u], users, !all)
		if err != nil {
			return nil, "patching failed: " + err.Error()
		}
		if refused != "" {
			return nil, refused
		}
		why, note := l.once.changed(r.Methods)
		if why != "" {
			return nil, why
		}
		if note != "" {
			p.note = note
		}
		if len(r.Classes) > 0 {
			p.show(r.Show, false)
		}
		for _, x := range r.Statics {
			p.statics = append(p.statics, static(x))
		}
		for _, c := range r.Classes {
			if !l.dexed[c.Name] {
				return nil, "the dex of " + c.Name[strings.LastIndexByte(c.Name, '/')+1:] + " has not been compared with the installed one yet"
			}
			if len(c.Dex) == 0 {
				return nil, "patching failed: no dex"
			}
			p.classes = append(p.classes, Class{Sig: "L" + c.Name + ";", Dex: c.Dex})
			k := *l.run.classes[c.Name]
			k.data, k.real = c.Data, nil
			next[c.Name] = &k
		}
	}
	base := l.run
	p.done = func(ok bool) {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.run != base {
			return
		}
		l.epoch++
		l.set = l.set || len(p.statics) > 0
		if !ok {
			l.run = nil
			return
		}
		run := l.run.clone()
		for _, f := range changed {
			run.text[f] = now[f]
		}
		for n, k := range next {
			run.classes[n] = k
			l.patched[n] = true
		}
		l.run, l.pending = run, true
	}
	return p, ""
}

// show adds what one module needs. unknown: not all callers were looked at.
func (p *push) show(s helper.Show, unknown bool) {
	switch {
	case s.How == helper.All || s.How == helper.Groups && unknown:
		p.all = true
	case s.How == helper.Direct:
		p.refresh = true
	}
	for _, k := range s.Keys {
		if !slices.Contains(p.keys, k) {
			p.keys = append(p.keys, k)
		}
	}
}

// usersOf are the running classes outside of a set that mention one of them, or another
// user; incomplete if there are too many.
func (l *live) usersOf(in map[string]bool) (out []helper.ClassFile, incomplete bool) {
	seen := map[string]bool{}
	todo := slices.Collect(maps.Keys(in))
	for len(todo) > 0 {
		n := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		for u := range l.users[n] {
			if in[u] || seen[u] {
				continue
			}
			seen[u] = true
			k := l.run.classes[u]
			if k == nil || k.data == nil || len(out) == maxUsers {
				return nil, true
			}
			out = append(out, helper.ClassFile{Name: u, Data: k.data})
			todo = append(todo, u)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, false
}

// ---- compiled code ---------------------------------------------------------------------

// adapt compares compiled classes with the running ones. Those that differ only in source
// positions need not be pushed. The others keep the group keys of the running composition
// where their code is the same, and only the changed parts are composed again.
func (l *live) adapt(ctx context.Context, todo []Class, c *code) *push {
	l.mu.Lock()
	defer l.mu.Unlock()
	p := &push{}
	kept := map[string][]byte{}
	raw := func() *push {
		if l.set {
			return &push{reinstall: "it is not certain which values the static fields have"}
		}
		return &push{classes: todo, all: true, raw: true, done: func(ok bool) {
			if ok {
				l.settled(c, nil)
			} else {
				l.unknown()
			}
		}}
	}
	if c == nil || l.run == nil || l.jvm == nil || !l.jvm.Alive() || len(todo) > maxUsers {
		return raw()
	}
	byUnit := map[int][]helper.Pair{}
	var rest []Class
	for _, t := range todo {
		name := strings.Trim(t.Sig, "L;")
		now, old := c.classes[name], l.run.classes[name]
		if now == nil {
			rest = append(rest, t) // made by D8, comes with the class it belongs to
			continue
		}
		if old == nil || old.data == nil || now.data == nil {
			return raw()
		}
		byUnit[now.unit] = append(byUnit[now.unit], helper.Pair{Name: name, Live: old.data, Real: now.data})
	}
	dexOf := map[string][]byte{}
	for _, t := range todo {
		dexOf[strings.Trim(t.Sig, "L;")] = t.Dex
	}
	for _, u := range slices.Sorted(maps.Keys(byUnit)) {
		in, files := map[string]bool{}, map[string]bool{}
		for _, x := range byUnit[u] {
			in[x.Name] = true
			files[l.run.classes[x.Name].owner] = true
		}
		users, incomplete := l.usersOf(in)
		for _, k := range l.run.classes {
			if files[k.owner] && !in[k.name] && k.data != nil && !slices.ContainsFunc(users, func(f helper.ClassFile) bool { return f.Name == k.name }) {
				users = append(users, helper.ClassFile{Name: k.name, Data: k.data})
			}
		}
		show, merged, err := l.jvm.Merge(ctx, l.units[u], byUnit[u], users)
		if err != nil {
			return raw()
		}
		changed := false
		for _, m := range merged {
			sig := "L" + m.Name + ";"
			why, note := l.once.changed(m.Methods)
			if why != "" {
				p.reinstall = why
			}
			if note != "" {
				p.note = note
			}
			switch {
			case m.Same && len(m.Dex) == 0:
				p.same = append(p.same, sig)
			case m.Same && l.dexed[m.Name]:
				p.lines = append(p.lines, Class{Sig: sig, Dex: m.Dex})
			case m.Initializer:
				p.reinstall = "a value of " + ShortName(sig) + " is computed only once, when its class is loaded"
			case !l.dexed[m.Name]:
				// this way of making dex is not proven for it: the compiled one, whose group
				// keys are not those of the running composition
				p.classes = append(p.classes, Class{Sig: sig, Dex: dexOf[m.Name]})
				p.all = true
				continue
			default:
				p.classes = append(p.classes, Class{Sig: sig, Dex: m.Dex})
				changed = true
			}
			kept[m.Name] = m.Data
		}
		if changed {
			p.show(show, incomplete)
		}
	}
	if len(rest) > 0 {
		p.classes = append(p.classes, rest...)
		p.all = true
	}
	p.done = func(ok bool) {
		if ok {
			l.settled(c, kept)
		} else {
			l.unknown()
		}
	}
	return p
}
