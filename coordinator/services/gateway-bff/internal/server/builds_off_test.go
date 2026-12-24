package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Whoever calls the address for builds of an installation without build-gateway is told so.
func TestBuildsOff(t *testing.T) {
	bff := startBFF("s3cret")
	call := func(method, path string) (int, string) {
		w := httptest.NewRecorder()
		bff.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(`{}`)))
		return w.Code, w.Body.String()
	}
	for _, c := range []string{
		"GET /v1/xcode-versions", "POST /v1/builds", "GET /v1/builds", "GET /v1/builds/b/logs", "PUT /v1/builds/b/source", "DELETE /v1/builds/b",
	} {
		method, path, _ := strings.Cut(c, " ")
		status, body := call(method, path)
		if status != http.StatusForbidden || body != `{"error":"builds_off","message":"iOS builds are not switched on at this installation"}`+"\n" {
			t.Errorf("%s: %d %s", c, status, body)
		}
	}
	for path, want := range map[string]int{"/v1/": 200, "/v1/buildsx": 404, "/v1/vpn/sessions": 404} {
		if status, body := call("GET", path); status != want {
			t.Errorf("%s: %d %s", path, status, body)
		}
	}
}
