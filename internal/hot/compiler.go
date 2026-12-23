package hot

import (
	"context"
	"time"

	"github.com/Azedevco/kun/internal/diag"
)

// Compiler is the seam between "edited sources" and "dex the device can load". Everything
// after it (JDWP, Compose, fallbacks) and before it (watching, queueing) does not care how
// the dex was made, so a faster implementation only has to provide this.
//
// Calls never overlap. The contract that keeps swaps correct:
//
//   - Baseline is called right after each full install, when Gradle's outputs are exactly
//     what is in the installed APK. All later answers are relative to that moment.
//   - The dex must be shaped the way the APK's was: ART refuses a class whose desugared
//     lambdas, synthetic accessors or access flags differ from the installed code, even if
//     the source did not change. In practice that means AGP's own D8 and its options.
//   - Compile must not touch what is installed, and a failed Compile must leave the
//     compiler usable for the next one.
type Compiler interface {
	// Name is shown with the timings ("gradle").
	Name() string
	// BeginInstall is called right before the build of a full install starts: a file saved
	// while that runs may or may not be in the APK.
	BeginInstall()
	// Baseline remembers the current build outputs as "what the APK contains".
	Baseline(ctx context.Context) error
	// Prewarm does the slow one-time work before the first Compile. The app is already on
	// screen; nothing changed since Baseline.
	Prewarm(ctx context.Context) error
	// Compile compiles the current sources. files are the ones saved since the last
	// successful Compile (absolute paths), a hint only: nil means "unknown, check all".
	// Source errors are returned as *BuildError.
	Compile(ctx context.Context, files []string) (*Output, error)
	// Initialized compares classes with the installed ones. reinstall: the change is in a
	// value that the app computed only once, when it loaded a class; note is what else a
	// swap does not change.
	Initialized(ctx context.Context, classes []Class) (reinstall, note string, err error)
	// Close stops whatever the compiler keeps running.
	Close() error
}

// Class is one class in a dex file of its own (ART wants exactly one class definition per
// redefinition).
type Class struct {
	Sig     string // "Lcom/x/Foo;"
	Dex     []byte
	Changed bool // differs from the baseline
}

// Output is the result of a successful Compile.
type Output struct {
	// Classes holds every class that differs from the baseline AND every class reported
	// since the baseline that is back to its original code: the process may still run the
	// edited version of those, so an undo has to be swapped in as well.
	Classes []Class
	// Reinstall is why the change cannot be swapped into a running process at all (a new
	// class, …); "" if it can.
	Reinstall string

	// By is the name of the compiler that did the work if it is not Compiler.Name, Why the
	// reason: a fast compiler hands over what it cannot do.
	By, Why string

	code *code // the sources and class files behind it, nil if they are not known

	Warnings    []diag.Diagnostic
	CompileTime time.Duration // sources → build outputs
	DexTime     time.Duration // build outputs → one-class dex files
}

// BuildError is a failed build: compile errors, or Text when there is no source position.
type BuildError struct {
	Diagnostics []diag.Diagnostic
	Text        string
}

func (e *BuildError) Error() string {
	for _, d := range e.Diagnostics {
		if d.Severity == "error" {
			return d.String()
		}
	}
	if e.Text != "" {
		return e.Text
	}
	return "build failed"
}
