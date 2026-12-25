// Command make-apk writes a small app for Android twice into a folder, for the journey of an
// install link in web/tests/install: unsigned.apk, as a build returns it that knows no key, and
// signed.apk, the same with the signature of its maker.
//
// Usage: make-apk <folder> <name> <package> <version> <megabytes> [test]
//
// With `test` it is a test version as a project makes it by itself: open for a debugger, signed
// with a key for tests, and here also for an older Android.
package main

import (
	"crypto/rand"
	"log"
	"os"
	"path/filepath"
	"strconv"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/apk/apktest"
)

func main() {
	args := os.Args[1:]
	test := len(args) == 6 && args[5] == "test"
	if len(args) != 5 && !test {
		log.Fatal("usage: make-apk <folder> <name> <package> <version> <megabytes> [test]")
	}
	size, err := strconv.Atoi(args[4])
	if err != nil {
		log.Fatal(err)
	}
	film := make([]byte, size<<20)
	_, _ = rand.Read(film)
	app, key := apktest.Shop, apktest.NewKey("Journey")
	app.Label, app.Package, app.Version = args[1], args[2], args[3]
	if test {
		app.Debuggable, app.TargetSDK, key = true, 34, apktest.NewKey("Android Debug")
	}
	unsigned := app.Unsigned(apktest.File{Name: "assets/film.mp4", Content: film})
	for name, content := range map[string][]byte{"unsigned.apk": unsigned, "signed.apk": key.Sign(unsigned)} {
		if err := os.WriteFile(filepath.Join(args[0], name), content, 0o600); err != nil {
			log.Fatal(err)
		}
	}
}
