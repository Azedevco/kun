// Package build runs tasks of the project's own Gradle and explains what came out of them:
// compile errors, APKs and test results.
package build

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Azedevco/kun/internal/diag"
	"github.com/Azedevco/kun/internal/hot"
	"github.com/Azedevco/kun/internal/project"
)

// Runner runs Gradle in a project.
type Runner struct {
	Project *project.Project
	Env     []string
	Extra   []string          // the user's own Gradle arguments
	Task    func(path string) // called when a task starts; may be nil
	Line    func(line string) // called with every line of output; may be nil
}

// Outcome is what a Gradle run did.
type Outcome struct {
	Diagnostics []diag.Diagnostic
	Text        string            // Gradle's explanation of a failure
	Tasks       map[string]string // executed task → "", "UP-TO-DATE", "FAILED", "NO-SOURCE", …
}

var reTask = regexp.MustCompile(`^> Task (:\S+)(?: ([A-Z-]+))?$`)

// Run executes the tasks. ok is false when Gradle failed; err is only ctx's error.
func (r *Runner) Run(ctx context.Context, args ...string) (out Outcome, ok bool, err error) {
	out.Tasks = map[string]string{}
	g := &hot.Gradle{Root: r.Project.Root, Env: r.Env, Output: func(l string) {
		if m := reTask.FindStringSubmatch(l); m != nil {
			// a task that prints something and then fails is listed twice
			out.Tasks[m[1]] = m[2]
			if r.Task != nil {
				r.Task(m[1])
			}
		}
		if r.Line != nil {
			r.Line(l)
		}
	}}
	out.Diagnostics, err = g.Run(ctx, append(slices.Clone(args), r.Extra...)...)
	if ctx.Err() != nil {
		return out, false, ctx.Err()
	}
	if err == nil {
		return out, true, nil
	}
	out.Text = err.Error()
	if be, isBuild := err.(*hot.BuildError); isBuild {
		out.Diagnostics, out.Text = be.Diagnostics, be.Text
	}
	return out, false, nil
}

// Hint adds what to do about a failure that Gradle only names.
func Hint(text, appID string) string {
	for _, h := range [][2]string{
		{"INSTALL_FAILED_UPDATE_INCOMPATIBLE", "the installed app is signed with another key; remove it with its data first: adb uninstall " + appID},
		{"INSTALL_FAILED_VERSION_DOWNGRADE", "a newer version is installed; remove it with its data first: adb uninstall " + appID},
		{"INSTALL_FAILED_OLDER_SDK", "the device runs an older Android than the minSdk of the app"},
		{"INSTALL_FAILED_INSUFFICIENT_STORAGE", "the device is full"},
		{"INSTALL_FAILED_USER_RESTRICTED", "allow the installation on the device (developer options: install via USB)"},
		{"SDK location not found", "set ANDROID_HOME or write sdk.dir=... into local.properties"},
		{"requires at least JVM runtime version", "install a newer JDK and set JAVA_HOME (see `kun doctor`)"},
		{"No matching client found for package name", "google-services.json does not contain this application id"},
	} {
		if strings.Contains(text, h[0]) {
			return h[1]
		}
	}
	return ""
}

// APK is a built package.
type APK struct {
	Path    string `json:"path"`
	Bytes   int64  `json:"bytes"`
	Variant string `json:"variant"`
	AppID   string `json:"app_id"`
}

// APKs lists what the last build of a build type ("debug", "release") produced.
func APKs(p *project.Project, m project.Module, buildType string) []APK {
	base := filepath.Join(p.Root, m.Dir, "build", "outputs", "apk")
	metas, _ := filepath.Glob(filepath.Join(base, buildType, "output-metadata.json"))
	flavored, _ := filepath.Glob(filepath.Join(base, "*", buildType, "output-metadata.json"))
	apks := []APK{}
	for _, f := range append(metas, flavored...) {
		var meta struct {
			ApplicationID string `json:"applicationId"`
			VariantName   string `json:"variantName"`
			Elements      []struct {
				OutputFile string `json:"outputFile"`
			} `json:"elements"`
		}
		b, err := os.ReadFile(f)
		if err != nil || json.Unmarshal(b, &meta) != nil {
			continue
		}
		for _, e := range meta.Elements {
			path := filepath.Join(filepath.Dir(f), e.OutputFile)
			if fi, err := os.Stat(path); err == nil {
				apks = append(apks, APK{path, fi.Size(), meta.VariantName, meta.ApplicationID})
			}
		}
	}
	return apks
}
