package create

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Field names the option a validation error is about.
type Field string

// The fields of Options that can be invalid.
const (
	FieldTemplate Field = "template"
	FieldName     Field = "name"
	FieldPackage  Field = "package"
	FieldDir      Field = "directory"
	FieldMinSDK   Field = "minSdk"
)

// FieldError is one invalid option.
type FieldError struct {
	Field Field
	Msg   string
}

func (e *FieldError) Error() string { return string(e.Field) + ": " + e.Msg }

// ValidationError holds every invalid option. errors.As finds the first *FieldError in it.
type ValidationError []*FieldError

func (v ValidationError) Error() string {
	s := make([]string, len(v))
	for i, e := range v {
		s[i] = e.Error()
	}
	return strings.Join(s, "; ")
}

// Unwrap lets errors.Is and errors.As look at each field error.
func (v ValidationError) Unwrap() []error {
	out := make([]error, len(v))
	for i, e := range v {
		out[i] = e
	}
	return out
}

// Validate checks all options. The result is nil or a ValidationError.
func (o Options) Validate() error {
	var v ValidationError
	add := func(f Field, err error) {
		if err != nil {
			v = append(v, &FieldError{f, err.Error()})
		}
	}
	if !slices.ContainsFunc(Templates(), func(t Info) bool { return t.ID == o.Template }) {
		add(FieldTemplate, fmt.Errorf("Unknown template '%s'", o.Template))
	}
	add(FieldName, ValidateName(o.Name))
	add(FieldPackage, ValidatePackage(o.Package))
	add(FieldDir, ValidateDir(o.Dir))
	if o.MinSDK < MinSDKFloor {
		add(FieldMinSDK, fmt.Errorf("The minimum SDK must be %d or higher", MinSDKFloor))
	}
	if v != nil {
		return v
	}
	return nil
}

// ValidateName checks an application name.
func ValidateName(s string) error {
	trimmed := strings.TrimFunc(s, isSpace)
	if trimmed == "" {
		return errors.New("A name is required")
	}
	if s != trimmed {
		return errors.New("The name must not start or end with a space")
	}
	if !utf8.ValidString(s) {
		return errors.New("The name is not valid UTF-8")
	}
	if strings.HasPrefix(s, ".") || strings.HasSuffix(s, ".") {
		return errors.New("The name must not start or end with a dot") // Gradle refuses it
	}
	for _, r := range s {
		ok := r >= 0x80 && unicode.IsGraphic(r) || isLetter(r) || isDigit(r) || r == ' ' || r == '_' || r == '-' || r == '.'
		if !ok {
			return fmt.Errorf("The name contains an invalid character: '%c'", r)
		}
	}
	return nil
}

// Java keywords and literals, and Kotlin hard keywords.
var reservedWords = strings.Fields(`
	abstract assert boolean break byte case catch char class const continue default do double
	else enum extends final finally float for goto if implements import instanceof int
	interface long native new package private protected public return short static strictfp
	super switch synchronized this throw throws transient try void volatile while true false
	null as fun in is object typealias typeof val var when`)

// ValidatePackage checks a package name.
func ValidatePackage(s string) error {
	if s == "" {
		return errors.New("A package name is required")
	}
	if len(s) > 200 {
		return errors.New("The package name is too long")
	}
	segs := strings.Split(s, ".")
	if len(segs) < 2 {
		return errors.New("The package name needs at least two segments (e.g. com.example)")
	}
	for _, seg := range segs {
		if seg == "" {
			return errors.New("The package name has an empty segment")
		}
		for i, r := range seg {
			letter := isLetter(r) || r == '_'
			if i == 0 && !isLetter(r) { // Kotlin reserves "_", and Android wants a letter
				return fmt.Errorf("'%s' must start with a letter", seg)
			}
			if !letter && !isDigit(r) {
				return fmt.Errorf("'%s' contains an invalid character", seg)
			}
		}
		if slices.Contains(reservedWords, seg) {
			return fmt.Errorf("'%s' is a reserved word", seg)
		}
	}
	// the Kotlin compiler refuses the first, class loaders the second
	if segs[0] == "kotlin" || segs[0] == "java" {
		return fmt.Errorf("Packages below '%s' are reserved", segs[0])
	}
	return nil
}

// ValidateDir checks the project directory: absolute (or "~/...") and missing or empty.
func ValidateDir(s string) error {
	if strings.TrimFunc(s, isSpace) == "" {
		return errors.New("A location is required")
	}
	p := expandHome(s)
	if !filepath.IsAbs(p) {
		return errors.New("The location must be an absolute path (starting with /)")
	}
	// Lstat of the cleaned path: a dangling link or a file with a trailing slash also counts.
	p = filepath.Clean(p)
	if _, err := os.Lstat(p); err != nil {
		return nil
	}
	if fi, err := os.Stat(p); err != nil || !fi.IsDir() {
		return errors.New("This path already exists and is not a folder")
	}
	if list, err := os.ReadDir(p); err != nil {
		return errors.New("Could not read the folder: " + err.Error())
	} else if len(list) > 0 {
		return errors.New("This folder already exists and is not empty")
	}
	return nil
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return home + p[1:]
	}
	return p
}

// Latin letters with diacritics and their ASCII forms ("Sınaq App" -> sinaqapp).
var foldASCII = func() map[rune]rune {
	m := map[rune]rune{}
	for to, from := range map[rune]string{
		'i': "ıİíìîïÍÎ",
		'e': "əƏéèêëÉ",
		'a': "áàâäãåÄÁÂ",
		's': "şŞșȘ",
		'c': "çÇćč",
		'g': "ğĞ",
		'o': "öÖóòôõÓ",
		'u': "üÜúùûÚ",
		'n': "ñÑ",
	} {
		for _, r := range from {
			m[r] = to
		}
	}
	return m
}()

// DerivePackage proposes com.example.<name in lowercase ASCII>. The result is always valid:
// "app" is added to what is not a package segment by itself (nothing left, a digit first, a
// reserved word).
func DerivePackage(name string) string {
	var b strings.Builder
	for _, r := range name {
		if f, ok := foldASCII[r]; ok {
			r = f
		}
		if r >= 'A' && r <= 'Z' {
			r += 'a' - 'A'
		}
		if (r >= 'a' && r <= 'z') || isDigit(r) || r == '_' {
			b.WriteRune(r)
		}
	}
	seg := strings.TrimLeft(b.String(), "_")
	if len(seg) > 100 {
		seg = seg[:100]
	}
	switch {
	case seg == "" || isDigit(rune(seg[0])):
		seg = "app" + seg
	case slices.Contains(reservedWords, seg):
		seg += "app"
	}
	return "com.example." + seg
}

func isLetter(r rune) bool { return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') }

func isDigit(r rune) bool { return r >= '0' && r <= '9' }

// isSpace is the white space of the wizard (it differs slightly from unicode.IsSpace).
func isSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0x85, 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}
