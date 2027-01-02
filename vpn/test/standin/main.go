// Command standin is our server for the sign-in on a computer that is thrown away: every address gets a mail with 123456, and
// everybody has 2 GRID (vpn/account/standin). What happens to them elsewhere is a page below /trial/.
//
//	standin <address to listen at> [file]
//
// The file has the line with which a test account of ours signs in to the service ({"do":"sign-in",...}). Then everybody
// gets that key, and with it the real VPN goes on.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/iogrid/iogrid/vpn/account/standin"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}

func run(args []string) error {
	if len(args) < 1 || len(args) > 2 {
		return errors.New("standin <address to listen at> [file]")
	}
	ours := standin.New()
	if len(args) == 2 {
		b, err := os.ReadFile(args[1])
		if err != nil {
			return err
		}
		// What is wrong in it is a secret as well, so nobody hears it.
		if json.Unmarshal(b, &ours.Real) != nil || ours.Real.ID == "" || ours.Real.Customer == "" || ours.Real.Key == "" {
			return fmt.Errorf("no sign-in is in %s", args[1])
		}
	}
	web := http.NewServeMux()
	web.Handle("/", ours)
	for what, change := range map[string]func(*standin.Server){
		"used-up":    func(o *standin.Server) { o.Available = "0" },
		"given":      func(o *standin.Server) { o.Available = "2000000000" },
		"signed-out": func(o *standin.Server) { clear(o.Devices) },
	} {
		web.HandleFunc("/trial/"+what, func(http.ResponseWriter, *http.Request) { ours.Set(change) })
	}
	web.HandleFunc("/trial/devices", func(w http.ResponseWriter, _ *http.Request) { // how many are still in the account
		ours.Set(func(o *standin.Server) { _, _ = fmt.Fprint(w, o.Left()) })
	})
	s := &http.Server{Addr: args[0], Handler: web, ReadHeaderTimeout: 10 * time.Second}
	return s.ListenAndServe()
}
