// Package main is the C library of wireguard-apple. Its functions are in ./api, so that another library can have them
// beside its own: one app can hold only one runtime of Go (mobile/iphone/engine of iogrid).
//
// Go makes a C library only out of a package with C in it, which is why this one names it.
package main

import "C"

import _ "golang.zx2c4.com/wireguard/apple/api"

func main() {}
