package watch

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Files: CLOSE_WRITE is a finished write, MOVED_TO a rename-save (write a temporary file,
// rename it over the original). Directories: CREATE / MOVED_TO to follow new ones.
const inotifyMask = syscall.IN_CLOSE_WRITE | syscall.IN_MOVED_TO | syscall.IN_MOVED_FROM |
	syscall.IN_CREATE | syscall.IN_DELETE | syscall.IN_ONLYDIR | syscall.IN_DONT_FOLLOW

type inotify struct {
	root string
	f    *os.File
	fd   int
	dirs map[int32]string
	wds  map[string]int32
	logf func(string, ...any)
}

func newNative(root string, logf func(string, ...any)) (source, error) {
	fd, err := syscall.InotifyInit1(syscall.IN_NONBLOCK | syscall.IN_CLOEXEC)
	if err != nil {
		return nil, fmt.Errorf("inotify: %w", err)
	}
	// non-blocking, so the runtime's poller waits for it and Close interrupts Read
	w := &inotify{root: root, f: os.NewFile(uintptr(fd), "inotify"), fd: fd, dirs: map[int32]string{}, wds: map[string]int32{}, logf: logf}
	if err := w.add(root, nil); err != nil {
		w.f.Close()
		return nil, err
	}
	return w, nil
}

// add watches dir and everything below it. found (may be nil) gets the files already there.
func (w *inotify) add(dir string, found func(string)) error {
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == w.root {
				return err
			}
			return nil // vanished meanwhile
		}
		if !d.IsDir() {
			if found != nil {
				found(path)
			}
			return nil
		}
		if skipDir(w.root, path) {
			return filepath.SkipDir
		}
		wd, err := syscall.InotifyAddWatch(w.fd, path, inotifyMask)
		if err != nil {
			if errors.Is(err, syscall.ENOSPC) {
				return errors.New("inotify watch limit reached (raise fs.inotify.max_user_watches)")
			}
			if path == w.root {
				return err
			}
			return nil
		}
		// the same directory after a rename keeps its watch: forget the old name
		if old, ok := w.dirs[int32(wd)]; ok && old != path {
			delete(w.wds, old)
		}
		w.dirs[int32(wd)] = path
		w.wds[path] = int32(wd)
		return nil
	})
}

// drop forgets a directory that was moved away; its watches would report old paths.
func (w *inotify) drop(dir string) {
	for path, wd := range w.wds {
		if path == dir || strings.HasPrefix(path, dir+"/") {
			_, _ = syscall.InotifyRmWatch(w.fd, uint32(wd))
			delete(w.wds, path)
			delete(w.dirs, wd)
		}
	}
}

func (w *inotify) run(ctx context.Context, emit func(string)) error {
	stop := context.AfterFunc(ctx, func() { w.f.Close() })
	defer stop()
	defer w.f.Close()
	buf := make([]byte, 64<<10)
	for {
		n, err := w.f.Read(buf)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		for b := buf[:n]; len(b) >= syscall.SizeofInotifyEvent; {
			wd := int32(binary.NativeEndian.Uint32(b))
			mask := binary.NativeEndian.Uint32(b[4:])
			size := int(binary.NativeEndian.Uint32(b[12:]))
			name := string(bytes.TrimRight(b[16:16+size], "\x00"))
			b = b[16+size:]
			if err := w.event(wd, mask, name, emit); err != nil {
				return err
			}
		}
	}
}

func (w *inotify) event(wd int32, mask uint32, name string, emit func(string)) error {
	if mask&syscall.IN_Q_OVERFLOW != 0 {
		// events were lost: rescan, and report something so that a build looks at the tree
		w.logf("inotify queue overflow, rescanning")
		if err := w.add(w.root, nil); err != nil {
			return err
		}
		emit(filepath.Join(w.root, "settings.gradle"))
		return nil
	}
	dir, ok := w.dirs[wd]
	if mask&syscall.IN_IGNORED != 0 {
		if ok {
			delete(w.dirs, wd)
			if w.wds[dir] == wd {
				delete(w.wds, dir)
			}
		}
		return nil
	}
	if !ok || name == "" {
		return nil
	}
	path := filepath.Join(dir, name)
	if mask&syscall.IN_ISDIR != 0 {
		switch {
		case mask&syscall.IN_MOVED_FROM != 0:
			w.drop(path)
		case mask&(syscall.IN_CREATE|syscall.IN_MOVED_TO) != 0:
			// files may have been written before the watch existed: report what is there
			return w.add(path, emit)
		}
		return nil
	}
	if mask&syscall.IN_CREATE != 0 {
		// The content follows with CLOSE_WRITE. Hard links and symlinks have no write.
		if fi, err := os.Lstat(path); err != nil || (fi.Mode().IsRegular() && fi.Size() == 0) {
			return nil
		}
	}
	emit(path)
	return nil
}
