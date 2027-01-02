// Package app is the panel with the switch for the VPN of this computer. It is one page, for a window or for a browser.
// It runs as the person, without rights of its own, and all it can do is docs/contracts/vpn-computer-v1.md.
package app

import (
	"context"
	"embed"
	"encoding/json"
	"io"
	"log"
	"net/http"

	"github.com/iogrid/iogrid/vpn/account"
	"github.com/iogrid/iogrid/vpn/computer"
)

//go:embed panel
var files embed.FS

// The kinds stand here because Windows may have others for the same names, and then the page does not run.
var kinds = map[string]string{
	"index.html": "text/html; charset=utf-8",
	"panel.css":  "text/css; charset=utf-8",
	"panel.js":   "text/javascript; charset=utf-8",
	"earning.js": "text/javascript; charset=utf-8",
	"dom.js":     "text/javascript; charset=utf-8",
	"globe.js":   "text/javascript; charset=utf-8",
	"places.js":  "text/javascript; charset=utf-8",
	"land.bin":   "application/octet-stream",
	"icon.png":   "image/png",
}

// The page needs so much room. With less it scrolls.
const (
	Width  = 320
	Height = 620
)

// Nothing comes from elsewhere, nothing goes elsewhere, and nobody can put the page into another one.
const rules = "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

const mostLine = 256 // bytes, as in the contract

// Computer is what the panel needs of the one it is on.
type Computer struct {
	// Ask hands one line of the contract to the service, and gives its answer back.
	Ask func(ctx context.Context, line []byte) ([]byte, error)
	// Here is roughly where it is, in degrees.
	Here func() (north, east float64, isKnown bool)
	// Account is the sign-in of the person. nil: nobody can sign in with this program.
	Account *account.Account
	// Earn is nil where no part can be added. Then the page leads to the website.
	Earn *Earning
	// IsClosed: while the VPN is on, the printers and disks beside it are closed, because of what the system calls this
	// network. Settings opens the system's own page for that. nil where they are never closed.
	IsClosed func() bool
	Settings func() error
}

// This is the computer that we are on.
func This() Computer {
	service := computer.Client{Socket: computer.Socket}
	mine, err := account.Mine(service)
	if err != nil {
		log.Print("the sign-in: ", err)
	}
	return Computer{Ask: service.Say, Here: computer.Here, Account: mine}
}

// Panel answers what the page asks:
//
//	GET  /        the page, and its files beside it
//	POST /ask     one line of the contract; the answer is that of the service, or {"error":"silent"} where there is none
//	GET  /here    {"north":47.4,"east":8.5}, or {} when it is not known
//	GET, POST /account  who is signed in, account.State; {} where nobody can. POST does one thing first:
//	              {"do":"code","email":..}, {"do":"use","code":..}, {"do":"change"}, {"do":"look"}, {"do":"sign-out"}, or
//	              {"do":"take"}: the VPN of this computer, which somebody else of it uses now
//	GET, POST /earn  the parts with which a computer earns, docs/contracts/earn-computer-v1.md; {} without them
//	GET  /beside  {"closed":true} while the printers and disks beside this computer are; {} where they never are
//	POST /settings opens the page of the system where the person can change that
//
// It does not look at who asks. A window hands the requests over inside the program; a server needs a door before it.
func Panel(c Computer) http.Handler {
	all := http.NewServeMux()
	for name, kind := range kinds {
		at := "/" + name
		if name == "index.html" {
			at = "/{$}"
		}
		all.HandleFunc("GET "+at, func(w http.ResponseWriter, _ *http.Request) {
			b, err := files.ReadFile("panel/" + name)
			if err != nil {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", kind)
			_, _ = w.Write(b)
		})
	}
	all.HandleFunc("GET /here", func(w http.ResponseWriter, _ *http.Request) {
		at := map[string]float64{}
		if north, east, ok := c.Here(); ok {
			at["north"], at["east"] = north, east
		}
		say(w, at)
	})
	all.HandleFunc("GET /account", c.signIn)
	all.HandleFunc("POST /account", c.signIn)
	all.HandleFunc("GET /earn", c.Earn.serve)
	all.HandleFunc("POST /earn", c.Earn.serve)
	all.HandleFunc("GET /beside", func(w http.ResponseWriter, _ *http.Request) {
		at := map[string]bool{}
		if c.IsClosed != nil {
			at["closed"] = c.IsClosed()
		}
		say(w, at)
	})
	all.HandleFunc("POST /settings", func(w http.ResponseWriter, _ *http.Request) {
		if c.Settings != nil {
			if err := c.Settings(); err != nil {
				log.Print("the settings: ", err)
			}
		}
		say(w, struct{}{})
	})
	all.HandleFunc("POST /ask", func(w http.ResponseWriter, r *http.Request) {
		line, err := io.ReadAll(io.LimitReader(r.Body, mostLine+1))
		if err != nil || len(line) > mostLine || !json.Valid(line) {
			say(w, trouble{computer.NotUnderstood})
			return
		}
		answer, err := c.Ask(r.Context(), line)
		if err != nil || !json.Valid(answer) {
			say(w, trouble{Silent})
			return
		}
		say(w, json.RawMessage(answer))
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", rules)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		all.ServeHTTP(w, r)
	})
}

// Silent is a code of ours beside those of the contract: the service does not answer.
const Silent computer.Problem = "silent"

type trouble struct {
	Error computer.Problem `json:"error"`
}

func say(w http.ResponseWriter, what any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(what)
}
