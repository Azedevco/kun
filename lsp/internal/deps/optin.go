package deps

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// OptIn is the set of opt-in markers the Gradle build enables for the whole project
// (`-opt-in=...` compiler arguments, `optIn("...")` language settings).
type OptIn struct {
	// Markers are fully-qualified marker annotation names, e.g. "kotlinx.coroutines.ExperimentalCoroutinesApi".
	Markers []string
	// All is set when the build enables opt-ins we cannot read (computed names, a loose mention
	// we could not parse): every marker must then be treated as opted in.
	All bool
}

// Has reports whether the marker (a fully-qualified name) is opted in project-wide.
func (o OptIn) Has(marker string) bool {
	if o.All {
		return true
	}
	for _, m := range o.Markers {
		if m == marker {
			return true
		}
	}
	return false
}

var (
	reOptInArg  = regexp.MustCompile(`["']-{1,2}X?opt-in[=:]([^"']*)["']`)
	reOptInCall = regexp.MustCompile(`\boptIn(?:\.add(?:All)?)?\s*\(([^)]*)\)`)
	reQuotedAny = regexp.MustCompile(`"([^"]*)"|'([^']*)'`)
	reLoose     = regexp.MustCompile(`(?i)opt-?in`)
	reFQName    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)+$`)
)

// FindOptIns scans the Gradle build files under root, and the Kotlin sources of convention plugins
// (build-logic, buildSrc), for project-wide opt-ins.
func FindOptIns(root string) OptIn {
	set := map[string]bool{}
	var res OptIn
	filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", ".gradle", "build", "node_modules", ".idea", "out":
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		isGradle := strings.HasSuffix(name, ".gradle") || strings.HasSuffix(name, ".gradle.kts")
		isLogic := false
		if !isGradle && (strings.HasSuffix(name, ".kt") || strings.HasSuffix(name, ".kts") || strings.HasSuffix(name, ".java")) {
			rel, _ := filepath.Rel(root, path)
			for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
				if seg == "buildSrc" || strings.HasPrefix(seg, "build-logic") || seg == "buildlogic" || seg == "convention" {
					isLogic = true
				}
			}
		}
		if !isGradle && !isLogic {
			return nil
		}
		if st, err := d.Info(); err != nil || st.Size() > 2<<20 {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		scanOptIns(stripComments(string(data)), set, &res)
		return nil
	})
	for m := range set {
		res.Markers = append(res.Markers, m)
	}
	sort.Strings(res.Markers)
	return res
}

func scanOptIns(src string, set map[string]bool, res *OptIn) {
	add := func(v string) {
		for _, m := range strings.Split(v, ",") {
			m = strings.TrimSpace(m)
			if m == "" {
				continue
			}
			if reFQName.MatchString(m) {
				set[m] = true
			} else {
				res.All = true // `$var`, concatenation, ...
			}
		}
	}
	rest := reOptInArg.ReplaceAllStringFunc(src, func(m string) string {
		add(reOptInArg.FindStringSubmatch(m)[1])
		return " "
	})
	rest = reOptInCall.ReplaceAllStringFunc(rest, func(m string) string {
		args := reOptInCall.FindStringSubmatch(m)[1]
		qs := reQuotedAny.FindAllStringSubmatch(args, -1)
		if len(qs) == 0 {
			res.All = true
		}
		for _, q := range qs {
			add(q[1] + q[2])
		}
		return " "
	})
	// anything else that mentions opt-ins (a different DSL, an argument list we cannot follow)
	for _, line := range strings.Split(rest, "\n") {
		l := strings.TrimSpace(line)
		if strings.HasPrefix(l, "import ") {
			continue
		}
		if reLoose.MatchString(strings.ReplaceAll(l, "RequiresOptIn", "")) {
			res.All = true
		}
	}
}
