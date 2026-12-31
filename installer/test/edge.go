//go:build ignore

// The edge of our service for help-over-the-line.sh and updates.sh. The program has one address for all of our service, and
// infra/k8s/traefik/ingressroutes.yaml shares it out; here this does. It writes no request down: the path of a question
// says which Mac helps.
//
//	edge <address to listen on> <providers-svc> <program-gateway>
//
// With EDGE_CERT and EDGE_KEY in its environment, two files, it speaks TLS.
//
// BREAK in its environment makes one thing wrong, which the kit has to find:
//
//	line      no Mac gets a line
//	answer    one bit of the Mac's answer is another one
//	second    an iPhone with a used code hears that it is let in
//	off       a question gets an answer although no Mac is there
package main

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"time"
)

func to(address string, change func(*http.Response) error) *httputil.ReverseProxy {
	u, err := url.Parse(address)
	if err != nil {
		log.Fatal(err)
	}
	return &httputil.ReverseProxy{FlushInterval: -1, ModifyResponse: change, Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(u)
		// These are between our services.
		for name := range r.Out.Header {
			if strings.HasPrefix(name, "X-Iogrid-") {
				r.Out.Header.Del(name)
			}
		}
		r.Out.Header.Set("X-Iogrid-From-Outside", "1")
	}}
}

func with(r *http.Response, status int, body []byte) {
	r.StatusCode, r.Body, r.ContentLength = status, io.NopCloser(bytes.NewReader(body)), int64(len(body))
	r.Header.Set("Content-Length", fmt.Sprint(len(body)))
}

func main() {
	broken := os.Getenv("BREAK")
	providers, gateway := to(os.Args[2], nil), to(os.Args[3], nil)
	heartbeats := to(os.Args[2], nil)
	h2c := &http.Transport{Protocols: new(http.Protocols)}
	h2c.Protocols.SetUnencryptedHTTP2(true)
	heartbeats.Transport = h2c
	help := to(os.Args[3], func(r *http.Response) error {
		asks := strings.HasSuffix(r.Request.URL.Path, "/ask")
		switch {
		case broken == "answer" && asks && r.StatusCode == http.StatusOK:
			body, err := io.ReadAll(r.Body)
			if err != nil {
				return err
			}
			body[len(body)-1] ^= 1
			with(r, http.StatusOK, body)
		case broken == "second" && !asks && r.StatusCode == http.StatusForbidden:
			with(r, http.StatusOK, []byte(`{"v":1,"sig":""}`))
		case broken == "off" && asks && r.StatusCode == http.StatusServiceUnavailable:
			with(r, http.StatusOK, nil)
		}
		return nil
	})

	all := http.NewServeMux()
	all.Handle("POST /iogrid.providers.v1.SchedulingService/StreamHeartbeats", heartbeats)
	all.Handle("/api/v1/providers/", providers)
	all.HandleFunc("/v1/line", func(w http.ResponseWriter, r *http.Request) {
		if broken == "line" {
			http.NotFound(w, r)
			return
		}
		gateway.ServeHTTP(w, r)
	})
	all.Handle("POST /v1/sign-in-help/{place}/join", help)
	all.Handle("POST /v1/sign-in-help/{place}/ask", help)
	all.Handle("POST /v1/sign-in-help/find", help)

	server := &http.Server{Addr: os.Args[1], Handler: all, ReadHeaderTimeout: 10 * time.Second, Protocols: new(http.Protocols)}
	server.Protocols.SetHTTP1(true)
	server.Protocols.SetUnencryptedHTTP2(true)
	if cert := os.Getenv("EDGE_CERT"); cert != "" {
		server.Protocols.SetHTTP2(true)
		log.Fatal(server.ListenAndServeTLS(cert, os.Getenv("EDGE_KEY")))
	}
	log.Fatal(server.ListenAndServe())
}
