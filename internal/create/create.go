// Package create generates new Kotlin app projects. It started as a port of the KotlinStudio
// "New Project" wizard and still makes the same projects; TestMatchesWizard lists every
// deliberate difference.
//
// Typical use:
//
//	o := create.Defaults("My App") // then override fields from flags or prompts
//	res, err := create.Create(o)
package create

import (
	"bytes"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Azedevco/kun/internal/project"
)

// "all:" keeps files that start with a dot or an underscore, should a template get one.
//
//go:embed all:templates
var templates embed.FS

// Template is the identifier of a project template.
type Template string

// The available templates.
const (
	Compose Template = "compose"
	Views   Template = "views"
	None    Template = "none"
	KMP     Template = "kmp"
)

// Info describes a template for galleries, prompts and help texts.
type Info struct {
	ID          Template
	Title       string
	Subtitle    string
	Description string
}

// Templates lists the templates in the order the wizard shows them. The first one is the default.
func Templates() []Info {
	return []Info{
		{Compose, "Empty Activity", "Jetpack Compose", "Creates an empty activity with Jetpack Compose (Material 3)."},
		{Views, "Empty Views Activity", "XML layout", "Creates an empty activity with an XML layout (android.widget views)."},
		{None, "No Activity", "app module only", "Creates a project with only an app module and a manifest without activities."},
		{KMP, "Kotlin Multiplatform", "Android + Desktop", "Android + Desktop (JVM): shared code in shared/commonMain, with androidApp and desktopApp modules."},
	}
}

// ParseTemplate finds a template by its ID or title, ignoring case.
func ParseTemplate(s string) (Template, bool) {
	for _, t := range Templates() {
		if strings.EqualFold(s, string(t.ID)) || strings.EqualFold(s, t.Title) {
			return t.ID, true
		}
	}
	return "", false
}

// SDKLevel is a minimum SDK choice offered to the user.
type SDKLevel struct {
	API   int
	Label string
}

// SDKLevels lists the choices of the wizard; the first one is the default.
func SDKLevels() []SDKLevel {
	return []SDKLevel{
		{24, "API 24: Android 7.0"},
		{26, "API 26: Android 8.0"},
		{28, "API 28: Android 9.0"},
		{30, "API 30: Android 11.0"},
		{33, "API 33: Android 13.0"},
		{34, "API 34: Android 14.0"},
	}
}

// MinSDKFloor is the lowest accepted minimum SDK. Levels outside SDKLevels are allowed
// from here up.
const MinSDKFloor = 21

// DefaultName is the application name the wizard starts with.
const DefaultName = "My Application"

// Options describes the project to create.
type Options struct {
	Template Template
	Name     string // application name, also the Gradle root project name
	Package  string // package name, also the application ID
	Dir      string // project directory: absolute, or starting with "~/"; missing or empty
	MinSDK   int
	SharedUI bool   // KMP only: Compose Multiplatform UI shared in commonMain
	SDKDir   string // Android SDK written to local.properties; "" writes no such file
}

// Defaults returns the values the wizard proposes for an application name.
func Defaults(name string) Options {
	return Options{
		Template: Compose,
		Name:     name,
		Package:  DerivePackage(name),
		Dir:      DefaultDir(name),
		MinSDK:   SDKLevels()[0].API,
		SharedUI: true,
		SDKDir:   project.FindSDK(""),
	}
}

// DefaultDir is ~/AndroidStudioProjects/<name without spaces>.
func DefaultDir(name string) string {
	home, _ := os.UserHomeDir() // the wizard uses an empty home if there is none
	return home + "/AndroidStudioProjects/" + strings.ReplaceAll(name, " ", "")
}

// Result describes a created project.
type Result struct {
	Dir   string   // the project directory
	Files []string // the files written, relative to Dir, '/'-separated
}

// writeFile is replaced by tests to make generation fail halfway.
var writeFile = os.WriteFile

// Create validates o and writes the project. The project is assembled in a hidden directory
// and renamed into place, so on failure nothing is left behind.
func Create(o Options) (res Result, err error) {
	if err := o.Validate(); err != nil {
		return Result{}, err
	}
	if o.Template != KMP {
		o.SharedUI = false
	}
	dir := filepath.Clean(expandHome(o.Dir))
	if _, err := os.Stat(dir); err == nil {
		return createInside(dir, o)
	}

	parents, err := makeParents(filepath.Dir(dir))
	defer func() {
		if err != nil {
			for i := len(parents) - 1; i >= 0; i-- {
				os.Remove(parents[i]) // only succeeds while the directory is empty
			}
		}
	}()
	if err != nil {
		return Result{}, &FieldError{FieldDir, "Could not create: " + err.Error()}
	}

	staging, err := makeStaging(filepath.Dir(dir))
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(staging) // nothing to remove after the rename

	files, err := generate(staging, o)
	if err != nil {
		return Result{}, err
	}
	// os.Rename refuses an existing directory, so a project that appeared meanwhile survives.
	if err := os.Rename(staging, dir); err != nil {
		return Result{}, &FieldError{FieldDir, "Could not create: " + err.Error()}
	}
	return Result{Dir: dir, Files: files}, nil
}

func makeStaging(parent string) (string, error) {
	var id [8]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	staging := filepath.Join(parent, ".kun-new-"+hex.EncodeToString(id[:]))
	if err := os.Mkdir(staging, 0o777); err != nil {
		return "", &FieldError{FieldDir, "Could not create: " + err.Error()}
	}
	return staging, nil
}

// createInside fills the existing empty directory dir. The directory itself stays: it may be
// somebody's current directory or a mount point.
func createInside(dir string, o Options) (Result, error) {
	staging, err := makeStaging(dir)
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(staging)
	files, err := generate(staging, o)
	if err != nil {
		return Result{}, err
	}
	entries, err := os.ReadDir(staging)
	if err != nil {
		return Result{}, err
	}
	var moved []string
	for _, e := range entries {
		dst := filepath.Join(dir, e.Name())
		if _, err = os.Lstat(dst); err == nil {
			err = fmt.Errorf("%s appeared meanwhile", dst)
		} else {
			err = os.Rename(filepath.Join(staging, e.Name()), dst)
		}
		if err != nil {
			for _, m := range moved {
				os.RemoveAll(m)
			}
			return Result{}, &FieldError{FieldDir, "Could not create: " + err.Error()}
		}
		moved = append(moved, dst)
	}
	return Result{Dir: dir, Files: files}, nil
}

// makeParents creates path and its missing ancestors and returns the directories it
// created, outermost first.
func makeParents(path string) (created []string, err error) {
	var missing []string
	for p := path; ; p = filepath.Dir(p) {
		if _, err := os.Stat(p); !errors.Is(err, fs.ErrNotExist) {
			break
		}
		missing = append(missing, p)
		if filepath.Dir(p) == p {
			break
		}
	}
	for i := len(missing) - 1; i >= 0; i-- {
		switch err := os.Mkdir(missing[i], 0o777); {
		case err == nil:
			created = append(created, missing[i])
		case !errors.Is(err, fs.ErrExist):
			return created, err
		}
	}
	return created, nil
}

type file struct {
	src string // path below templates/
	dst string // path in the project, '/'-separated
}

// layout lists the template files of a project.
func layout(o Options) []file {
	pkg := strings.ReplaceAll(o.Package, ".", "/")
	root := "common"
	if o.Template == KMP {
		root = "kmp"
	}
	files := []file{
		{root + "/build.gradle.kts", "build.gradle.kts"},
		{root + "/settings.gradle.kts", "settings.gradle.kts"},
		{"common/gradle.properties", "gradle.properties"},
		{"common/gradlew", "gradlew"},
		{"common/gradlew.bat", "gradlew.bat"},
		{"common/gradle/wrapper/gradle-wrapper.jar", "gradle/wrapper/gradle-wrapper.jar"},
		{"common/gradle/wrapper/gradle-wrapper.properties", "gradle/wrapper/gradle-wrapper.properties"},
		{"common/gitignore", ".gitignore"},
	}
	if o.Template == KMP {
		common := "shared/src/commonMain/kotlin/" + pkg + "/"
		files = append(files,
			file{"kmp/shared.build.gradle.kts", "shared/build.gradle.kts"},
			file{"kmp/Greeting.kt", common + "Greeting.kt"},
			file{"kmp/Platform.kt", common + "Platform.kt"},
			file{"kmp/Platform.android.kt", "shared/src/androidMain/kotlin/" + pkg + "/Platform.android.kt"},
			file{"kmp/Platform.jvm.kt", "shared/src/jvmMain/kotlin/" + pkg + "/Platform.jvm.kt"},
			file{"kmp/androidApp.build.gradle.kts", "androidApp/build.gradle.kts"},
			file{"kmp/AndroidManifest.xml", "androidApp/src/main/AndroidManifest.xml"},
			file{"kmp/MainActivity.kt", "androidApp/src/main/kotlin/" + pkg + "/MainActivity.kt"},
			file{"kmp/desktopApp.build.gradle.kts", "desktopApp/build.gradle.kts"},
			file{"kmp/Main.kt", "desktopApp/src/main/kotlin/" + pkg + "/Main.kt"},
		)
		if o.SharedUI {
			files = append(files, file{"kmp/App.kt", common + "App.kt"})
		}
		return files
	}
	dir := map[Template]string{Compose: "compose", Views: "views", None: "noactivity"}[o.Template]
	files = append(files,
		file{dir + "/app.build.gradle.kts", "app/build.gradle.kts"},
		file{dir + "/AndroidManifest.xml", "app/src/main/AndroidManifest.xml"},
	)
	if o.Template != None {
		files = append(files, file{dir + "/MainActivity.kt", "app/src/main/java/" + pkg + "/MainActivity.kt"})
	}
	if o.Template == Views {
		files = append(files, file{"views/activity_main.xml", "app/src/main/res/layout/activity_main.xml"})
	}
	return files
}

// generate writes the project into the empty directory root.
func generate(root string, o Options) ([]string, error) {
	var written []string
	put := func(rel string, data []byte) error {
		path := filepath.Join(root, filepath.FromSlash(rel))
		err := os.MkdirAll(filepath.Dir(path), 0o777)
		if err == nil {
			err = writeFile(path, data, 0o644)
		}
		if err == nil && rel == "gradlew" {
			err = os.Chmod(path, 0o755) // embedding drops file modes
		}
		if err != nil {
			return fmt.Errorf("Could not write: %s: %w", rel, err)
		}
		written = append(written, rel)
		return nil
	}
	for _, f := range layout(o) {
		data, err := templates.ReadFile("templates/" + f.src)
		if err != nil {
			return nil, err
		}
		if !strings.HasPrefix(f.src, "common/gradle") || strings.HasSuffix(f.src, ".kts") {
			data = []byte(subst(string(data), o))
		}
		if err := put(f.dst, data); err != nil {
			return nil, err
		}
	}
	if o.SDKDir == "" {
		return written, nil
	}
	// Backslashes are escape characters in .properties files (Windows paths).
	sdk := strings.ReplaceAll(o.SDKDir, `\`, `\\`)
	var props bytes.Buffer
	fmt.Fprintf(&props, "## Generated by kun. Do not commit this file.\nsdk.dir=%s\n", sdk)
	if err := put("local.properties", props.Bytes()); err != nil {
		return nil, err
	}
	return written, nil
}

// subst fills the placeholders of a text template.
func subst(s string, o Options) string {
	s = strings.ReplaceAll(s, "{{NAME}}", o.Name)
	s = strings.ReplaceAll(s, "{{PKG}}", o.Package)
	s = strings.ReplaceAll(s, "{{MINSDK}}", strconv.Itoa(o.MinSDK))
	return condBlocks(s, "COMPOSE", o.SharedUI)
}

// condBlocks keeps "{{#KEY}}" blocks when on and "{{^KEY}}" blocks when not; the marker
// lines ("{{#KEY}}", "{{^KEY}}", "{{/KEY}}" on their own line) are dropped.
func condBlocks(s, key string, on bool) string {
	if !strings.Contains(s, "{{") {
		return s
	}
	var b strings.Builder
	keep := true
	for _, line := range strings.SplitAfter(s, "\n") {
		switch strings.TrimFunc(line, isSpace) {
		case "{{#" + key + "}}":
			keep = on
		case "{{^" + key + "}}":
			keep = !on
		case "{{/" + key + "}}":
			keep = true
		default:
			if keep {
				b.WriteString(line)
			}
		}
	}
	return b.String()
}
