package deps

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// JDKHome returns the root of an installed JDK that ships jmods (JAVA_HOME, else the JDK that
// the `java` found on PATH belongs to), or "".
func JDKHome() string {
	var cands []string
	if h := os.Getenv("JAVA_HOME"); h != "" {
		cands = append(cands, h)
	}
	if p, err := exec.LookPath("java"); err == nil {
		if rp, err := filepath.EvalSymlinks(p); err == nil {
			cands = append(cands, filepath.Dir(filepath.Dir(rp)))
		}
	}
	for _, c := range cands {
		if exists(filepath.Join(c, "jmods", "java.base.jmod")) {
			return c
		}
	}
	return ""
}

// JDKJar converts the installed JDK's java.base module (a JMOD: a zip behind a 4-byte header,
// classes under classes/) into a plain jar in the cache and returns its path. It returns an
// error when no JDK with jmods is installed, in which case callers fall back to built-in knowledge.
func JDKJar() (string, error) {
	home := JDKHome()
	if home == "" {
		return "", fmt.Errorf("no JDK with jmods found (JAVA_HOME / java on PATH)")
	}
	return jmodToJar(filepath.Join(home, "jmods", "java.base.jmod"), filepath.Join(CacheDir(), "jdk"))
}

func jmodToJar(jmod, cacheDir string) (string, error) {
	st, err := os.Stat(jmod)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	fmt.Fprintln(h, "v1", jmod, st.Size(), st.ModTime().UnixNano())
	out := filepath.Join(cacheDir, "java.base-"+hex.EncodeToString(h.Sum(nil))[:12]+".jar")
	if exists(out) {
		return out, nil
	}
	zr, err := zip.OpenReader(jmod) // Go accepts the JMOD header as prepended data
	if err != nil {
		return "", err
	}
	defer zr.Close()
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return "", err
	}
	tmp := out + ".tmp"
	of, err := os.Create(tmp)
	if err != nil {
		return "", err
	}
	zw := zip.NewWriter(of)
	for _, f := range zr.File {
		if !strings.HasPrefix(f.Name, "classes/") || !strings.HasSuffix(f.Name, ".class") {
			continue
		}
		name := strings.TrimPrefix(f.Name, "classes/")
		if name == "module-info.class" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			continue
		}
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err == nil {
			_, err = io.Copy(w, rc)
		}
		rc.Close()
		if err != nil {
			of.Close()
			os.Remove(tmp)
			return "", err
		}
	}
	if err := zw.Close(); err != nil {
		of.Close()
		os.Remove(tmp)
		return "", err
	}
	if err := of.Close(); err != nil {
		os.Remove(tmp)
		return "", err
	}
	return out, os.Rename(tmp, out)
}
