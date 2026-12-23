//go:build !linux

package watch

import "errors"

// kqueue needs an open file per watched file and ReadDirectoryChangesW a lot of code for
// little gain here: elsewhere the source tree is polled.
func newNative(string, func(string, ...any)) (source, error) {
	return nil, errors.New("no native watcher on this system")
}
