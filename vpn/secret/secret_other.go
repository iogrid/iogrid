//go:build !windows

// Package secret keeps what nobody but one account of this computer may read.
package secret

// Seals: here the rights of the file are all there is. It is for its owner alone, in a folder for its owner alone.
const Seals = false

func Seal(open []byte) ([]byte, error)   { return open, nil }
func Open(sealed []byte) ([]byte, error) { return sealed, nil }
