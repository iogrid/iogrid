// made-up-app writes a small app for Android to its output, one that nobody has signed. The
// tests of the whole way of a build (coordinator/tests/builds) return it as a result: they are
// in another module, and what they return is read as a real app is.
package main

import (
	"log"
	"os"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/apk/apktest"
)

func main() {
	if _, err := os.Stdout.Write(apktest.Shop.Unsigned()); err != nil {
		log.Fatal(err)
	}
}
