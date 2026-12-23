package deps

import (
	"archive/zip"
	"testing"
)

func TestJDKJar(t *testing.T) {
	if JDKHome() == "" {
		t.Skip("no JDK with jmods installed")
	}
	jar, err := jmodToJar(JDKHome()+"/jmods/java.base.jmod", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.OpenReader(jar)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name == "java/lang/Thread.class" {
			return
		}
	}
	t.Fatal("java/lang/Thread.class missing from converted jar")
}
