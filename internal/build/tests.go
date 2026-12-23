package build

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/Azedevco/kun/internal/project"
	"github.com/Azedevco/kun/internal/source"
)

var (
	reKMP      = regexp.MustCompile(`(?i)kotlin["'(._-]*multiplatform`)
	reAndroid  = regexp.MustCompile(`(?i)android[._-]?(application|library)`)
	reJVM      = regexp.MustCompile(`(?i)kotlin["'(._-]*jvm\b|\bjava-library\b|\bjava-gradle-plugin\b|\bkotlin-dsl\b|(?m)^\s*(id\(["'])?` + "`?" + `(java|application)` + "`?" + `(["']\))?\s*$`)
	reJVMNamed = regexp.MustCompile(`(?m)^\s*jvm\s*\(\s*["'](\w+)["']`)
	reJVMPlain = regexp.MustCompile(`(?m)^\s*jvm\s*(\(\s*\)|\{|\(\s*\)\s*\{)`)
	reAndroidT = regexp.MustCompile(`(?m)^\s*androidTarget\b`)
)

// TestTask is the task that runs the unit tests of a module on this computer. known is false
// for a module whose build script does not tell what it is (convention plugins).
func TestTask(p *project.Project, m project.Module) (tasks []string, known bool) {
	var lines []string
	for _, l := range strings.Split(p.BuildScript(m), "\n") {
		if !strings.Contains(l, "apply false") {
			lines = append(lines, l)
		}
	}
	s := strings.Join(lines, "\n")
	add := func(t string) { tasks = append(tasks, m.Task(t)) }
	has := func(dir string) bool { return isDir(filepath.Join(p.Root, m.Dir, "src", dir)) }
	switch {
	case reKMP.MatchString(s):
		if n := reJVMNamed.FindStringSubmatch(s); n != nil {
			add(n[1] + "Test")
		} else if reJVMPlain.MatchString(s) {
			add("jvmTest")
		}
		if reAndroidT.MatchString(s) && (len(tasks) == 0 || has("androidUnitTest")) {
			add("testDebugUnitTest")
		}
		if strings.Contains(s, "withHostTest") && (len(tasks) == 0 || has("androidHostTest")) {
			add("testAndroidHostTest")
		}
		return tasks, len(tasks) > 0
	case reAndroid.MatchString(s):
		add("testDebugUnitTest")
	case reJVM.MatchString(s):
		add("test")
	default:
		for _, a := range p.Apps {
			if a.Path == m.Path {
				add("testDebugUnitTest")
			}
		}
	}
	return tasks, len(tasks) > 0
}

func isDir(p string) bool { fi, err := os.Stat(p); return err == nil && fi.IsDir() }

// HasTests reports whether the module has a source set for unit tests.
func HasTests(p *project.Project, m project.Module) bool {
	dirs, _ := os.ReadDir(filepath.Join(p.Root, m.Dir, "src"))
	for _, d := range dirs {
		n := d.Name()
		if d.IsDir() && (strings.HasPrefix(n, "test") || strings.HasSuffix(n, "Test")) &&
			n != "androidTest" && n != "androidInstrumentedTest" && n != "androidDeviceTest" {
			return true
		}
	}
	return false
}

// TestReport sums up the results of test tasks.
type TestReport struct {
	Total    int       `json:"total"`
	Passed   int       `json:"passed"`
	Failed   int       `json:"failed"`
	Skipped  int       `json:"skipped"`
	Failures []Failure `json:"failures"`
}

// Failure is one failed test. File and Line are where the project's code failed; File is ""
// when the stack trace does not touch it.
type Failure struct {
	Class   string `json:"class"`
	Name    string `json:"name"`
	Message string `json:"message"`
	File    string `json:"file"`
	Line    int    `json:"line"`
	Trace   string `json:"trace"`
}

type junitSuite struct {
	Cases []struct {
		Name    string    `xml:"name,attr"`
		Class   string    `xml:"classname,attr"`
		Failure *junitBad `xml:"failure"`
		Error   *junitBad `xml:"error"`
		Skipped *struct{} `xml:"skipped"`
	} `xml:"testcase"`
}

type junitBad struct {
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr"`
	Text    string `xml:",chardata"`
}

// Results reads the JUnit reports of the test tasks that ran; tasks is Outcome.Tasks.
// Reports of tasks that did not get to run are left from an older build and do not count.
func Results(p *project.Project, tasks map[string]string, x *source.Index) TestReport {
	r := TestReport{Failures: []Failure{}}
	for _, m := range p.Modules {
		dirs, _ := filepath.Glob(filepath.Join(p.Root, m.Dir, "build", "test-results", "*"))
		for _, d := range dirs {
			outcome, ran := tasks[":"+strings.TrimPrefix(m.Task(filepath.Base(d)), ":")]
			if !ran || outcome == "NO-SOURCE" || outcome == "SKIPPED" {
				continue
			}
			files, _ := filepath.Glob(filepath.Join(d, "*.xml"))
			sort.Strings(files)
			for _, f := range files {
				r.read(f, x)
			}
		}
	}
	return r
}

func (r *TestReport) read(path string, x *source.Index) {
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var s junitSuite
	if xml.Unmarshal(b, &s) != nil {
		return
	}
	for _, c := range s.Cases {
		r.Total++
		bad := c.Failure
		if bad == nil {
			bad = c.Error
		}
		switch {
		case c.Skipped != nil:
			r.Skipped++
			continue
		case bad == nil:
			r.Passed++
			continue
		}
		r.Failed++
		f := Failure{Class: c.Class, Name: strings.TrimSuffix(strings.TrimSuffix(c.Name, "[jvm]"), "()"), Message: strings.TrimSpace(bad.Message), Trace: strings.TrimSpace(bad.Text)}
		if f.Message == "" {
			f.Message, _, _ = strings.Cut(f.Trace, "\n")
		}
		// the project's innermost frame, but rather a line of the test than of a helper
		for _, l := range strings.Split(f.Trace, "\n") {
			fr, ok := source.ParseFrame(l)
			if !ok {
				continue
			}
			if file, ok := x.Find(fr); ok {
				inTest := fr.Class == c.Class || strings.HasPrefix(fr.Class, c.Class+"$")
				if f.File == "" || inTest {
					f.File, f.Line = file, fr.Line
				}
				if inTest {
					break
				}
			}
		}
		r.Failures = append(r.Failures, f)
	}
}

// LenientTests is an init script: with several modules a filter matches nothing in some of
// them, which is no failure.
const LenientTests = `// Written by kun into its cache directory, for "kun test FILTER".
allprojects {
    tasks.withType(org.gradle.api.tasks.testing.AbstractTestTask).configureEach {
        filter.failOnNoMatchingTests = false
    }
}
`
