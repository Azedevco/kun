package helper

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/Azedevco/kun/internal/dex"
)

// Show is how a change gets to the screen.
type Show struct {
	// How is Direct, Groups or All.
	How string
	// Keys of Compose groups to throw away and compose again.
	Keys []int32
}

// Values of Show.How.
const (
	Direct = "direct" // run all composables again, `remember` state lives
	Groups = "groups" // compose the groups Keys anew
	All    = "all"    // compose everything anew
)

// ClassFile is a compiled class by its path without ".class".
type ClassFile struct {
	Name string
	Data []byte
}

// LiteralFile is a source file with changed literals and the classes made of the old text.
type LiteralFile struct {
	Before, After string
	Classes       []ClassFile
}

// Changed is a class with new code.
type Changed struct {
	Name      string
	Data, Dex []byte
}

// Static is a field that got its value from a literal when its class was loaded. Kind is
// S, I, J, F, D or Z like the first letter of its type before Calls convert it.
type Static struct {
	Owner, Field, Desc string
	Kind               byte
	Value              string
	Calls              []Call // static methods, each takes the result of the one before
}

// Call names a method.
type Call struct{ Owner, Name, Desc string }

// Patch is the result of a literal edit.
type Patch struct {
	Show
	Methods []string // as dex.Key: with new code, or reading one of Statics
	Statics []Static
	Classes []Changed
}

func classFields(l []ClassFile) []string {
	out := []string{strconv.Itoa(len(l))}
	for _, c := range l {
		out = append(out, c.Name, string(c.Data))
	}
	return out
}

// Literal changes the constants in the classes of files. refused says why that is not
// possible or not certain to be right. dirs have class files of the project, users are the
// classes of other files that mention those of files or each other; complete: all of them.
// consts are names of constants that do not start with a capital letter.
func (c *Client) Literal(ctx context.Context, o DexOptions, dirs, consts []string, files []LiteralFile, users []ClassFile, complete bool) (p *Patch, refused string, err error) {
	req := append(append([]string{"literal"}, o.fields()...), strconv.Itoa(len(dirs)))
	all := "complete"
	if !complete {
		all = "partial"
	}
	req = append(append(req, dirs...), strconv.Itoa(len(consts)))
	req = append(append(req, consts...), all, strconv.Itoa(len(files)))
	for _, f := range files {
		req = append(append(req, f.Before, f.After), classFields(f.Classes)...)
	}
	r, err := c.Call(ctx, append(req, classFields(users)...)...)
	if err != nil {
		return nil, "", err
	}
	in := fields{l: r}
	if len(r) == 2 && string(r[0]) == "refused" {
		return nil, string(r[1]), nil
	}
	p = &Patch{Show: in.show()}
	for n := in.num(); n > 0 && !in.bad; n-- {
		p.Methods = append(p.Methods, in.str())
	}
	for n := in.num(); n > 0 && !in.bad; n-- {
		s := Static{Owner: in.str(), Field: in.str(), Desc: in.str(), Kind: (in.str() + " ")[0], Value: in.str()}
		for k := in.num(); k > 0 && !in.bad; k-- {
			s.Calls = append(s.Calls, Call{in.str(), in.str(), in.str()})
		}
		p.Statics = append(p.Statics, s)
	}
	for n := in.num(); n > 0 && !in.bad; n-- {
		p.Classes = append(p.Classes, Changed{in.str(), in.next(), in.next()})
	}
	return p, "", in.err()
}

// Warm runs edits of a file for a moment and throws the results away: the JVM is several
// times faster after it has seen the code some times.
func (c *Client) Warm(ctx context.Context, o DexOptions, dirs []string, f LiteralFile) error {
	req := append(append([]string{"warm"}, o.fields()...), strconv.Itoa(len(dirs)))
	req = append(append(req, dirs...), f.Before)
	_, err := c.Call(ctx, append(req, classFields(f.Classes)...)...)
	return err
}

// Pair is the same class as it runs and as it was compiled.
type Pair struct {
	Name       string
	Live, Real []byte
}

// Merged says what is different.
type Merged struct {
	Name string
	// Same: only source positions differ. Dex is empty if the line numbers do not.
	Same bool
	// Initializer: a value that was computed when the class was loaded.
	Initializer bool
	Methods     []string // the changed ones, as dex.Key
	// Data is the compiled class with the group keys of the running one where the code is
	// the same, so that the running composition still fits; Dex is made of it.
	Data, Dex []byte
}

// Merge compares classes that run with compiled ones. users are all other classes that
// may call them.
func (c *Client) Merge(ctx context.Context, o DexOptions, pairs []Pair, users []ClassFile) (Show, []Merged, error) {
	req := append(append([]string{"merge"}, o.fields()...), strconv.Itoa(len(pairs)))
	for _, p := range pairs {
		req = append(req, p.Name, string(p.Live), string(p.Real))
	}
	r, err := c.Call(ctx, append(req, classFields(users)...)...)
	if err != nil {
		return Show{}, nil, err
	}
	in := fields{l: r}
	show := in.show()
	var out []Merged
	for n := in.num(); n > 0 && !in.bad; n-- {
		m := Merged{Name: in.str()}
		kind := in.str()
		m.Same, m.Initializer = kind == "same", kind == "initializer"
		if l := in.str(); l != "" {
			for _, x := range strings.Split(l, "\n") {
				m.Methods = append(m.Methods, dex.Key("L"+m.Name+";", x, ""))
			}
		}
		m.Data, m.Dex = in.next(), in.next()
		out = append(out, m)
	}
	if len(out) != len(pairs) {
		in.bad = true
	}
	return show, out, in.err()
}

// fields reads a reply.
type fields struct {
	l   [][]byte
	bad bool
}

func (f *fields) next() []byte {
	if len(f.l) == 0 {
		f.bad = true
		return nil
	}
	b := f.l[0]
	f.l = f.l[1:]
	return b
}

func (f *fields) str() string { return string(f.next()) }

func (f *fields) num() int {
	n, err := strconv.Atoi(f.str())
	if err != nil {
		f.bad = true
	}
	return n
}

func (f *fields) show() Show {
	s := Show{How: f.str()}
	for n := f.num(); n > 0 && !f.bad; n-- {
		s.Keys = append(s.Keys, int32(f.num()))
	}
	return s
}

func (f *fields) err() error {
	if f.bad {
		return errors.New("bad reply")
	}
	return nil
}
