//go:build !linux

package main

import "errors"

// forAndroid is for the machine with Linux. On a Mac this program shows an iPhone.
func (d *demo) forAndroid() error {
	return errors.New("this machine has no phone with Android")
}
