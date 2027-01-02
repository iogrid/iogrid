//go:build !linux && !windows

package main

import "io"

// takeOut is not for a Mac: the app does it there, which has the sign-in.
func takeOut(io.Writer) {}
