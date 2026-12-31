package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestChooseRegion(t *testing.T) {
	const asia, europe, america = `{"region":"asia","healthy_providers":1,"total_providers":9}`,
		`{"region":"europe","healthy_providers":3,"total_providers":3}`,
		`{"region":"america","healthy_providers":0,"total_providers":5}`
	cases := []struct {
		name, asked string
		status      int
		answer      string
		want        string // empty = it must fail
	}{
		{"the most machines online, not the most machines", "", 200, `{"regions":[` + asia + `,` + america + `,` + europe + `]}`, "europe"},
		{"as many everywhere: the first", "", 200, `{"regions":[` + asia + `,{"region":"africa","healthy_providers":1}]}`, "asia"},
		{"no machine is online", "", 200, `{"regions":[` + america + `]}`, ""},
		{"no region", "", 200, `{"regions":[],"count":0}`, ""},
		{"the server is in trouble", "", 500, `{"regions":[` + europe + `]}`, ""},
		{"not an answer", "", 200, `<html>`, ""},
		{"asked for: stays as it is", "america", 500, ``, "america"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/vpn/regions" {
					t.Errorf("asked for %s", r.URL.Path)
				}
				w.WriteHeader(c.status)
				_, _ = w.Write([]byte(c.answer))
			}))
			defer server.Close()
			got, err := chooseRegion(server.URL, c.asked)
			if got != c.want || (err == nil) != (c.want != "") {
				t.Fatalf("got %q, %v; want %q", got, err, c.want)
			}
		})
	}
}
