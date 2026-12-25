// Command make-app writes an .xcarchive with a small app to its standard output, for the journey
// of an install link in web/tests/install.
//
// Usage: make-app <name> <bundle identifier> <version> <megabytes>
package main

import (
	"crypto/rand"
	"log"
	"os"
	"strconv"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/archive/apptest"
)

func main() {
	if len(os.Args) != 5 {
		log.Fatal("usage: make-app <name> <bundle identifier> <version> <megabytes>")
	}
	size, err := strconv.Atoi(os.Args[4])
	if err != nil {
		log.Fatal(err)
	}
	film := make([]byte, size<<20)
	_, _ = rand.Read(film) // it cannot be packed, so the file is as large as it says
	if _, err := os.Stdout.Write(apptest.Archive(os.Args[1], os.Args[2], os.Args[3], map[string][]byte{"film.mov": film})); err != nil {
		log.Fatal(err)
	}
}
