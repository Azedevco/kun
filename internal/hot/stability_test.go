package hot

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Azedevco/kun/internal/classfile"
)

func TestStability(t *testing.T) {
	u := &unit{kotlinTask: &kotlinTask{Args: []string{"-Xplugin=" + composePlugin}, Sources: []string{"Ui.kt", "Model.kt", "Vm.kt", "Deep.kt", "Face.kt"}}, files: map[string]*classInfo{}}
	now := map[string]*source{}
	for _, f := range u.Sources {
		now[f] = &source{}
	}
	add := func(owner string, k classfile.Class) *classfile.Class {
		u.files[k.Name+".class"] = &classInfo{owner: owner, class: &k}
		return &k
	}
	ui := add("Ui.kt", classfile.Class{Name: "x/UiKt", Composable: []string{"x/Data", "x/Vm", "x/Face", "lib/Other"}})
	add("Model.kt", classfile.Class{Name: "x/Data", Inferred: true, Stability: 1})
	add("Model.kt", classfile.Class{Name: "x/Out$In", Inferred: true, Stability: 1})
	add("Model.kt", classfile.Class{Name: "x/Box", Inferred: true, Stability: 0b101, TypeParams: 2})
	add("Vm.kt", classfile.Class{Name: "x/Vm", Inferred: true, StableRefs: nil, Composable: []string{"x/Deep"}})
	add("Deep.kt", classfile.Class{Name: "x/Deep", Inferred: true})

	add("Face.kt", classfile.Class{Name: "x/Face", Interface: true})
	if u.incremental("Ui.kt") {
		t.Error("a full build taken for an incremental one")
	}

	// the stable class needs no source, the others do, also indirectly
	if got := u.together([]string{"Ui.kt"}, now); !slices.Equal(got, []string{"Ui.kt", "Vm.kt", "Deep.kt", "Face.kt"}) {
		t.Errorf("together: %q", got)
	}
	conf := filepath.Join(t.TempDir(), "conf")
	mine := filepath.Join(t.TempDir(), "mine")
	if err := os.WriteFile(mine, []byte("java.time.*"), 0o644); err != nil {
		t.Fatal(err)
	}
	lines := func() []string {
		args := u.withStability([]string{"-P", stabilityOption + mine, "a"}, []string{"Ui.kt"}, conf)
		if !slices.Equal(args, []string{"-P", stabilityOption + conf, "a"}) {
			t.Errorf("args: %q", args)
		}
		b, _ := os.ReadFile(conf)
		l := strings.Fields(string(b))
		slices.Sort(l)
		return l
	}
	if got := lines(); !slices.Equal(got, []string{"java.time.*", "x.Box<*,_>", "x.Data", "x.Out.In"}) {
		t.Errorf("configuration: %q", got)
	}
	// what the installed version asks at run time stays that way
	ui.StableRefs = []string{"x/Data", "x/Vm"}
	if got := u.together([]string{"Ui.kt"}, now); !slices.Equal(got, []string{"Ui.kt", "Face.kt"}) || !u.incremental("Ui.kt") {
		t.Errorf("together after an incremental build: %q", got)
	}
	if got := lines(); slices.Contains(got, "x.Data") {
		t.Errorf("configuration after an incremental build: %q", got)
	}
}
