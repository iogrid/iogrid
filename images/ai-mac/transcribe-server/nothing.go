//go:build !transcribe

package main

import "errors"

// Without the library, for the tests and for whoever reads the code: ../build.sh builds with the tag transcribe.
func load(string, int, bool) (ear, error) {
	return nil, errors.New("this transcribe-server was built without transcribe.cpp")
}
