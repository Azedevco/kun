package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Azedevco/kun/internal/create"
	"github.com/Azedevco/kun/internal/project"
)

// maxMinSDK is the targetSdk of the templates.
const maxMinSDK = 36

func checkMinSDK(t create.Template, n int) error {
	low := create.MinSDKFloor
	if t == create.Compose || t == create.KMP {
		low = composeMinSDK
	}
	if n < low || n > maxMinSDK {
		return fmt.Errorf("The minimum SDK of this template is a number from %d to %d", low, maxMinSDK)
	}
	return nil
}

// composeMinSDK is what the androidx.activity and Compose versions of the templates need.
const composeMinSDK = 23

func newProject(_ context.Context, c *cli) error {
	o, err := newOptions(c.opt, c.set, c.args, c.canAsk(), c.in, c.out)
	if err != nil {
		return err
	}
	res, err := create.Create(o)
	if err != nil {
		var v create.ValidationError
		if errors.As(err, &v) {
			return failf(exitUsage, "%s", explain(v))
		}
		return failf(exitFail, "%v", err)
	}
	c.add("dir", res.Dir)
	c.add("name", o.Name)
	c.add("template", o.Template)
	c.add("package", o.Package)
	c.add("min_sdk", o.MinSDK)
	c.add("files", res.Files)
	first := ""
	for _, want := range []string{"App.kt", "MainActivity.kt", "AndroidManifest.xml"} {
		for _, f := range res.Files {
			if first == "" && strings.HasSuffix(f, "/"+want) {
				first = f
			}
		}
	}
	c.say("%s in %s (%s, %s, Android API %d and newer)", c.paint(green, "created "+o.Name), short(res.Dir), o.Template, o.Package, o.MinSDK)
	if o.SDKDir == "" {
		c.say("%s", c.paint(yellow, "The Android SDK was not found: install it and set ANDROID_HOME (see `kun doctor`)"))
	}
	c.say("\nNext:")
	if wd, err := os.Getwd(); err != nil || resolved(wd) != resolved(res.Dir) {
		c.say("  cd %s", shellQuote(short(res.Dir)))
	}
	if o.Template == create.None {
		c.say("  %-14s build the app; it has no activity to start yet", "kun build")
	} else {
		c.say("  %-14s build, start, and apply every file you save", "kun")
	}
	if o.Template == create.KMP {
		c.say("  %-14s start the desktop app", "./gradlew :desktopApp:run")
	}
	c.say("Then edit %s", first)
	return nil
}

func explain(v create.ValidationError) string {
	flags := map[create.Field]string{create.FieldTemplate: "--template", create.FieldName: "name", create.FieldPackage: "--package", create.FieldDir: "--dir", create.FieldMinSDK: "--min-sdk"}
	var s []string
	for _, e := range v {
		s = append(s, flags[e.Field]+": "+e.Msg)
	}
	return strings.Join(s, "\n     ")
}

// newOptions turns flags, and answers when ask is set, into a project description.
func newOptions(opt options, set map[string]bool, args []string, asking bool, in io.Reader, out io.Writer) (o create.Options, err error) {
	name := create.DefaultName
	named := len(args) > 0
	if named {
		name = args[0]
	} else if set["dir"] && !asking {
		// kun new --dir path/MyApp
		if abs, err := filepath.Abs(opt.Dir); err == nil && create.ValidateName(filepath.Base(abs)) == nil {
			name = filepath.Base(abs)
		}
	}
	t := create.Compose
	if set["template"] {
		var ok bool
		if t, ok = create.ParseTemplate(opt.Template); !ok {
			return o, failf(exitUsage, "--template is compose, views, none or kmp, not %q", opt.Template)
		}
	}
	if named {
		if err := create.ValidateName(name); err != nil {
			return o, failf(exitUsage, "name: %v", err)
		}
	} else if asking {
		if name, err = ask(in, out, "Name", name, create.ValidateName); err != nil {
			return o, err
		}
	}
	if asking && !set["template"] {
		var titles []string
		for _, i := range create.Templates() {
			titles = append(titles, fmt.Sprintf("%-8s %s", i.ID, i.Description))
		}
		n, err := pick(in, out, "Template", titles, "1")
		if err != nil {
			return o, err
		}
		t = create.Templates()[n].ID
	}
	o = create.Defaults(name)
	o.Template = t
	o.SDKDir = project.FindSDK("")
	o.SharedUI = t == create.KMP && !opt.NoSharedUI
	if opt.NoSharedUI && t != create.KMP {
		return o, failf(exitUsage, "--no-shared-ui is for --template kmp")
	}
	if asking && t == create.KMP && !set["no-shared-ui"] {
		s, err := ask(in, out, "Share the Compose UI between Android and desktop (y/n)", "y", func(s string) error {
			if s = strings.ToLower(s); s != "y" && s != "n" && s != "yes" && s != "no" {
				return errors.New("y or n")
			}
			return nil
		})
		if err != nil {
			return o, err
		}
		o.SharedUI = strings.HasPrefix(strings.ToLower(s), "y")
	}
	if set["package"] {
		o.Package = opt.Package
	} else if asking {
		if o.Package, err = ask(in, out, "Package", o.Package, create.ValidatePackage); err != nil {
			return o, err
		}
	}
	o.Dir = strings.ReplaceAll(name, " ", "")
	if set["dir"] {
		o.Dir = opt.Dir
	} else if asking {
		check := func(s string) error {
			p, err := absolute(s)
			if err != nil {
				return err
			}
			return create.ValidateDir(p)
		}
		if o.Dir, err = ask(in, out, "Folder", o.Dir, check); err != nil {
			return o, err
		}
	}
	if o.Dir == "" {
		return o, failf(exitUsage, "--dir: A location is required")
	}
	if o.Dir, err = absolute(o.Dir); err != nil {
		return o, err
	}
	if set["min-sdk"] {
		o.MinSDK = opt.MinSDK
	} else if asking {
		check := func(s string) error {
			n, err := strconv.Atoi(s)
			if err != nil {
				n = 0
			}
			return checkMinSDK(t, n)
		}
		s, err := ask(in, out, "Minimum SDK", strconv.Itoa(o.MinSDK), check)
		if err != nil {
			return o, err
		}
		o.MinSDK, _ = strconv.Atoi(s)
	}
	if err := checkMinSDK(t, o.MinSDK); err != nil {
		return o, failf(exitUsage, "--min-sdk: %v", err)
	}
	return o, nil
}

func absolute(p string) (string, error) {
	if p == "~" || strings.HasPrefix(p, "~/") {
		return p, nil // create knows the home directory
	}
	return filepath.Abs(p)
}

func shellQuote(s string) string {
	if strings.ContainsFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-+~", r) || r > 0x7f)
	}) {
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	return s
}
