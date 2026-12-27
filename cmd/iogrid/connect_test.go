package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const programForTest = "0123456789abcdef0123456789abcdef"

// firstLine hands on what the tool prints.
type firstLine chan string

func (c firstLine) Write(b []byte) (int, error) {
	c <- strings.TrimSpace(string(b))
	return len(b), nil
}

// A service that has no direct way, as one of today: everything goes through the door, with the key.
func TestConnectGoesThroughTheDoorUntilThereIsAWay(t *testing.T) {
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" && r.Header.Get("X-Iogrid-Api-Key") != "k" {
			t.Errorf("%s without the key", r.URL.Path)
		}
		switch {
		case r.URL.Path == "/v1/programs":
			_, _ = io.WriteString(w, `{"programs":[{"id":"`+programForTest+`","name":"shop","state":"ready"},{"id":"f","name":"shop","state":"ended"}]}`)
		case strings.HasSuffix(r.URL.Path, "/direct"):
			http.NotFound(w, r)
		default:
			body, _ := io.ReadAll(r.Body)
			_, _ = io.WriteString(w, r.Method+" "+r.URL.String()+" "+r.Header.Get("Authorization")+" "+string(body))
		}
	}))
	defer service.Close()
	t.Setenv("IOGRID_BUILD_URL", service.URL)
	t.Setenv("IOGRID_API_KEY", " k\n")
	for _, one := range []struct {
		args       []string
		path, want string
	}{
		{[]string{"shop", "--port", "0"}, "/a/b?c=d", "POST /v1/programs/" + programForTest + "/http/a/b?c=d Bearer mine hello"},
		{[]string{"--port=0", programForTest[:6]}, "/", "POST /v1/programs/" + programForTest + "/http/ Bearer mine hello"},
		{[]string{"ai"}, "/embeddings", "POST /v1/ai/embeddings  hello"},
		{[]string{"ai"}, "/chat/completions", "POST /v1/ai/chat/completions  hello"},
	} {
		ctx, stop := context.WithCancel(t.Context())
		printed, done := make(firstLine, 9), make(chan error, 1)
		go func() { done <- runConnect(ctx, one.args, func(string, ...any) {}, printed) }()
		var at string
		select {
		case at = <-printed:
		case err := <-done:
			t.Fatal(err)
		case <-time.After(10 * time.Second):
			t.Fatal("no address")
		}
		r, _ := http.NewRequestWithContext(ctx, http.MethodPost, at+one.path, strings.NewReader("hello"))
		r.Header.Set("Authorization", "Bearer mine")
		r.Close = true // the next one listens at the same port
		answer, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(answer.Body)
		_ = answer.Body.Close()
		if string(got) != one.want {
			t.Errorf("%v: %q", one.args, got)
		}
		stop()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("it does not end")
		}
	}
	for args, want := range map[string]string{
		"":            "which program",
		"a b":         "one program at a time",
		"ai --tcp":    "of yours",
		"a --port x":  "invalid value",
		"nothing":     "no program",
		"a --port -1": "a number up to",
	} {
		if err := runConnect(t.Context(), strings.Fields(args), func(string, ...any) {}, io.Discard); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", args, err)
		}
	}
}

// What has to be private goes to no door, whatever our service offers.
func TestPrivateTakesNoDoor(t *testing.T) {
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/programs":
			_, _ = io.WriteString(w, `{"programs":[{"id":"`+programForTest+`","name":"shop","state":"ready"}]}`)
		case strings.HasSuffix(r.URL.Path, "/direct"):
			http.NotFound(w, r)
		default:
			t.Errorf("%s came to the door", r.URL.Path)
		}
	}))
	defer service.Close()
	t.Setenv("IOGRID_BUILD_URL", service.URL)
	t.Setenv("IOGRID_API_KEY", "k")
	for args, path := range map[string]string{"shop --private": "/", "ai --private": "/chat/completions"} {
		ctx, stop := context.WithCancel(t.Context())
		printed, done := make(firstLine, 9), make(chan error, 1)
		go func() { done <- runConnect(ctx, strings.Fields(args), func(string, ...any) {}, printed) }()
		var at string
		select {
		case at = <-printed:
		case err := <-done:
			t.Fatal(err)
		}
		r, _ := http.NewRequestWithContext(ctx, http.MethodPost, at+path, strings.NewReader(`{"model":"small"}`))
		r.Close = true
		answer, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		_ = answer.Body.Close()
		if answer.StatusCode != http.StatusServiceUnavailable {
			t.Errorf("%s: %s", args, answer.Status)
		}
		stop()
		<-done
	}
}
