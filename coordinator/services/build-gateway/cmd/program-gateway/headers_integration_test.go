//go:build integration

package main

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// The programs of two customers on one computer. One of them answers with more and more headers, up to what no
// HTTP/2 connection survives: that ends these requests, and neither the line nor the request of the other customer.
func TestHeadersThatAreTooLargeEndOneRequest(t *testing.T) {
	const (
		second    = "0123456789abcdef0123456789abcde0"
		secondRun = "fedcba9876543210fedcba9876543211"
		atLeast   = 8 * time.Second // so long is the other request open
	)
	h := build(t)
	h.daemon()
	pod, addr := h.pod()
	h.way, h.customer = newCable(t, addr), newCable(t, addr)
	h.exec(`DELETE FROM programs WHERE id IN ($1, $2)`, program, second)
	h.exec(`DELETE FROM program_lines WHERE provider_id = $1`, computer)
	for _, p := range [][3]string{{program, mySpace, itsRun}, {second, hisSpace, secondRun}} {
		h.exec(`INSERT INTO programs (id, workspace_id, user_id, key_name, spec, port, state) VALUES ($1, $2, 'u', 'k', '{}', 8080, 'ready')`, p[0], p[1])
		h.exec(`INSERT INTO program_runs (id, program_id, copy, provider_id, state) VALUES ($1, $2, 1, $3, 'ready')`, p[2], p[0], computer)
	}
	home := start(t, []string{"LINE_AUTHORIZATION=Bearer " + h.credential, "RUST_LOG=iogrid_line=debug"}, h.example, h.way.url(), itsRun, secondRun)
	home.says(t, "up")

	o, begin := h.open(), time.Now()
	for round := 0; round < 2 || time.Since(begin) < atLeast; round++ {
		for _, c := range []struct {
			kb, status int
			code       string
		}{
			{40, http.StatusOK, ""},
			{52, http.StatusBadGateway, "program_failed"},
			{68, http.StatusBadGateway, "program_failed"},
			{80, http.StatusBadGateway, "program_failed"},
			{100, http.StatusBadGateway, "program_failed"},
			{200, http.StatusBadGateway, "program_failed"},
			{360, http.StatusBadGateway, "program_failed"},
		} {
			resp, err := h.send(his, second, fmt.Sprintf("/headers/%d", c.kb), strings.NewReader("x"))
			if err != nil {
				t.Fatalf("%d KB: %v", c.kb, err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if got := resp.Header.Get("Iogrid-Error"); resp.StatusCode != c.status || got != c.code {
				t.Errorf("%d KB: %d %q, want %d %q", c.kb, resp.StatusCode, got, c.status, c.code)
			}
			if got := len(resp.Header.Values("X-Large")); c.status == http.StatusOK && got != c.kb/4 {
				t.Errorf("%d KB: %d headers", c.kb, got)
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	if _, err := io.WriteString(o.rest, " and half"); err != nil {
		t.Error(err)
	}
	_ = o.rest.Close()
	h.hears("the request of the other customer", o, 5*time.Second, "200  POST /open\nhalf and half")
	h.works()
	for len(home.lines) > 0 {
		t.Errorf("the computer said %q", <-home.lines)
	}
	if strings.Contains(pod.log.String(), "DATA RACE") {
		t.Error("a data race")
	}
}
