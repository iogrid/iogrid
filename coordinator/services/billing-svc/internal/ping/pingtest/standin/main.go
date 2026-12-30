// Command standin runs the stand-in for Ping as a program, for the browser journey of the
// website (web/tests/journey) and for trying things out. No money, no chain, no Ping.
//
//	LISTEN_ADDR  where it answers, as in 127.0.0.1:4000
//	EVENTS       where its signed messages go: https://<our API>/api/v1/webhooks/ping
//	DIR          where it writes the files "token" and "events" that billing-svc reads
//	NO_SECRET    when it is set there is no file "events" and no signature v1: billing-svc then
//	             checks the messages with the public keys that it asks for, as it does for a
//	             merchant who made his token himself
//
// Its page /pay/<payment> is the one of the buyer. What a buyer does not press:
// POST /do/<payment>/clear, /restricted, /expire, /cancel or /back, which gives the money back.
//
// Nobody pays here, so the receipts say so (simulated), unless REAL is set: then they look as
// if somebody had paid, for a billing-svc that takes no test payments.
package main

import (
	"bytes"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping/pingtest"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping/wire"
)

var page = template.Must(template.New("").Parse(`<!doctype html><html lang="en"><meta name="viewport" content="width=device-width">
<title>Stand-in for Ping</title>
<h1>{{.Description}}</h1><p>{{.Quantity}} × {{.Price.UnitMinor}} cents, from {{.BuyerLabel}}</p>
<form method="post"><button name="how" value="played">Pay</button> <button name="how" value="unchecked">Pay, and be checked for longer</button>
<button name="how" value="wrong">Pay a wrong amount</button> <button name="how" value="fail">Pay, but it fails</button></form>
<p><a href="{{.Back}}">Back without paying</a></p></html>`))

// back is where the buyer goes from here. It names the payment and says nothing about its end.
func back(id string, o wire.Order) string {
	u, err := url.Parse(o.ReturnURL)
	if err != nil {
		log.Print(err)
		return ""
	}
	q := u.Query()
	q.Set("payment", id)
	u.RawQuery = q.Encode()
	return u.String()
}

// pay is what each button of the page does.
func pay(ping *pingtest.Ping, id, how string) pingtest.Event {
	played := os.Getenv("REAL") == ""
	switch how {
	case "played":
		return ping.Pay(id, func(r *wire.Receipt) {
			pingtest.Played(r)
			r.Simulated = &played
		})
	case "wrong":
		return ping.PayWrong(id, func(u *wire.Unmatched) { u.Simulated = &played })
	}
	return ping.Pay(id, func(r *wire.Receipt) { r.PayerCheck, r.Simulated = &how, &played })
}

func main() {
	ping := pingtest.New()
	ping.Checkout = "http://" + os.Getenv("LISTEN_ADDR") + "/pay/"
	files := map[string]string{"token": ping.Tokens[0], "events": ping.Secrets[0]}
	if os.Getenv("NO_SECRET") != "" {
		ping.Secrets = nil
		delete(files, "events")
	}
	for name, value := range files {
		if err := os.WriteFile(filepath.Join(os.Getenv("DIR"), name), []byte(value+"\n"), 0o600); err != nil {
			log.Fatal(err)
		}
	}

	mux := http.NewServeMux()
	mux.Handle("/v1/", ping)
	mux.HandleFunc("GET /readyz", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("GET /pay/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		o := ping.Asked(id)
		if err := page.Execute(w, struct {
			wire.Order
			Back string
		}{o, back(id, o)}); err != nil {
			log.Print(err)
		}
	})
	mux.HandleFunc("POST /pay/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if r.FormValue("how") == "fail" { // the buyer stays here and may pay after all
			ping.Fail(id)
			http.Redirect(w, r, r.URL.Path+"?failed", http.StatusSeeOther)
			return
		}
		go tell(ping, pay(ping, id, r.FormValue("how")))
		http.Redirect(w, r, back(id, ping.Asked(id)), http.StatusSeeOther)
	})
	mux.HandleFunc("POST /do/{id}/{what}", func(_ http.ResponseWriter, r *http.Request) {
		switch id, what := r.PathValue("id"), r.PathValue("what"); what {
		case "expire":
			tell(ping, ping.Expire(id))
		case "cancel":
			tell(ping, ping.Change(id, func(p *pingtest.Payment) { p.Status = "canceled" }))
		case "back":
			tell(ping, ping.Change(id, func(p *pingtest.Payment) {
				for i := range p.Receipts {
					p.Receipts[i].RefundedQuantity = &p.Receipts[i].Quantity
				}
			}))
		default:
			tell(ping, ping.Checked(id, what))
		}
	})
	srv := &http.Server{Addr: os.Getenv("LISTEN_ADDR"), Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(srv.ListenAndServe())
}

// tell sends a message until somebody takes it.
func tell(ping *pingtest.Ping, e pingtest.Event) {
	for range 20 {
		header, body := ping.Message(e)
		req, err := http.NewRequest(http.MethodPost, os.Getenv("EVENTS"), bytes.NewReader(body))
		if err != nil {
			log.Fatal(err)
		}
		req.Header = header
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode/100 == 2 {
				return
			}
			log.Printf("the message about %s got %d", e.Payment.ID, resp.StatusCode)
		}
		time.Sleep(time.Second)
	}
}
