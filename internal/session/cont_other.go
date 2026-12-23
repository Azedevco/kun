//go:build !(linux || darwin || freebsd || netbsd || openbsd)

package session

import "context"

func onContinue(context.Context, func()) {}
