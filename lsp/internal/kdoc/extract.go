package kdoc

import (
	"archive/zip"
	"io"
	"strings"

	"github.com/Azedevco/KotlineLSP/internal/kotlin"
)

// maxSourceSize skips pathological files.
const maxSourceSize = 8 << 20

// ExtractJar reads a sources jar and indexes the documentation of its Kotlin and Java files.
// Only one source file is held in memory at a time.
func ExtractJar(path string) (*Index, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	ix := newIndex()
	for _, f := range zr.File {
		isKt, isJava := strings.HasSuffix(f.Name, ".kt"), strings.HasSuffix(f.Name, ".java")
		if (!isKt && !isJava) || f.UncompressedSize64 > maxSourceSize || strings.HasSuffix(f.Name, "package-info.java") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			continue
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			continue
		}
		if isKt {
			ExtractKotlin(ix, string(data))
		} else {
			ExtractJava(ix, string(data))
		}
	}
	return ix, nil
}

// ExtractKotlinSource indexes one in-memory Kotlin source.
func ExtractKotlinSource(src string) *Index {
	ix := newIndex()
	ExtractKotlin(ix, src)
	return ix
}

// ExtractJavaSource indexes one in-memory Java source.
func ExtractJavaSource(src string) *Index {
	ix := newIndex()
	ExtractJava(ix, src)
	return ix
}

// ExtractKotlin adds the documented public declarations of a Kotlin source to ix.
func ExtractKotlin(ix *Index, src string) {
	if !strings.Contains(src, "/**") {
		return
	}
	f := kotlin.Parse(src, false)
	var walk func(ds []*kotlin.Decl, path []string)
	walk = func(ds []*kotlin.Decl, path []string) {
		for _, d := range ds {
			if d.HasModifier("private") || d.HasModifier("internal") {
				continue
			}
			name := d.Name
			switch d.Kind {
			case kotlin.KindClass, kotlin.KindInterface, kotlin.KindObject:
				if name == "" && strings.Contains(d.ClassWord, "companion") {
					name = "Companion"
				}
				ix.add(KClass, f.Package, path, name, nil, false, d.Doc)
				walk(d.Children, append(path[:len(path):len(path)], name))
			case kotlin.KindTypeAlias:
				ix.add(KClass, f.Package, path, name, nil, false, d.Doc)
			case kotlin.KindFunction:
				params := make([]string, len(d.Params))
				for i, p := range d.Params {
					params[i] = NormType(p.Type)
				}
				ix.add(KFunction, f.Package, path, name, params, true, d.Doc)
			case kotlin.KindProperty, kotlin.KindEnumEntry:
				ix.add(KProperty, f.Package, path, name, nil, false, d.Doc)
			}
		}
	}
	walk(f.Decls, nil)
}
