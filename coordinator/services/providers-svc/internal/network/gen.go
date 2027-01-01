//go:build ignore

// gen prints networks.txt anew, from the list of today:
//
//	go run gen.go > networks.txt
//
// Once in a few months is enough: a network seldom changes what it is for, and a new one is "not known" until then.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"slices"
	"time"
)

const source = "https://raw.githubusercontent.com/ipverse/as-metadata/master/as.json"

func main() {
	resp, err := http.Get(source)
	if err != nil {
		log.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		log.Fatal(resp.Status)
	}
	var all []struct {
		ASN      uint32
		Metadata struct{ Category string }
	}
	if err := json.NewDecoder(resp.Body).Decode(&all); err != nil {
		log.Fatal(err)
	}
	of := map[string][]uint32{}
	for _, n := range all {
		of[n.Metadata.Category] = append(of[n.Metadata.Category], n.ASN)
	}
	out := bufio.NewWriter(os.Stdout)
	fmt.Fprintf(out, "# What the networks of the internet are for, by their numbers. Made by gen.go on %s out of\n", time.Now().UTC().Format(time.DateOnly))
	fmt.Fprintln(out, "# https://github.com/ipverse/as-metadata (CC0-1.0). Do not change it here: our corrections are in network.go.")
	// A line has the numbers of one thousand, so a new list changes few lines.
	for _, category := range []string{"hosting", "isp"} {
		if len(of[category]) < 1000 {
			log.Fatalf("the list names only %d networks as %q: has it changed its words?", len(of[category]), category)
		}
		slices.Sort(of[category])
		fmt.Fprint(out, category)
		for i, asn := range of[category] {
			separator := " "
			if i == 0 || asn/1000 != of[category][i-1]/1000 {
				separator = "\n"
			}
			fmt.Fprint(out, separator, asn)
		}
		fmt.Fprintln(out)
	}
	if err := out.Flush(); err != nil {
		log.Fatal(err)
	}
}
