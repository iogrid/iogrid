//go:build ignore

// A program like a browser: it keeps its connection to a website and asks again on it, twice a second. Each line says
// when, whose address the website saw ("own", "none", "another"), and whether the connection was the one of before.
//
//	OWN=<own address> open <seconds>
package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"os"
	"strconv"
	"strings"
	"time"
)

func main() {
	seconds, err := strconv.Atoi(os.Args[1])
	if err != nil {
		panic(err)
	}
	c := http.Client{Timeout: 3 * time.Second}
	for begun := time.Now(); time.Since(begun) < time.Duration(seconds)*time.Second; time.Sleep(500 * time.Millisecond) {
		seen, conn := "none", "a new connection"
		r, _ := http.NewRequest(http.MethodGet, "https://www.cloudflare.com/cdn-cgi/trace", nil)
		r = r.WithContext(httptrace.WithClientTrace(r.Context(), &httptrace.ClientTrace{GotConn: func(i httptrace.GotConnInfo) {
			if i.Reused {
				conn = "the same connection"
			}
		}}))
		if a, err := c.Do(r); err == nil {
			text, _ := io.ReadAll(a.Body)
			_ = a.Body.Close()
			for line := range strings.Lines(string(text)) {
				if ip, ok := strings.CutPrefix(strings.TrimSpace(line), "ip="); ok {
					if seen = "another"; ip == os.Getenv("OWN") {
						seen = "own"
					}
				}
			}
		}
		fmt.Printf("%.1f %s %s\n", time.Since(begun).Seconds(), seen, conn)
	}
}
