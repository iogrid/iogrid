package madeup

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

type story struct {
	Name  string `json:"name"`
	Steps []struct {
		Open        int               `json:"open"`
		Forced      bool              `json:"forced"`
		WithVersion int               `json:"with_version"`
		Of          int               `json:"of"`
		Call        string            `json:"call"`
		Key         string            `json:"key"`
		Headers     map[string]string `json:"headers"`
		Body        any               `json:"body"`
		Package     string            `json:"package"`
		Times       int               `json:"times"`
		Cut         int               `json:"cut"`
		Status      int               `json:"status"`
		Answer      map[string]any    `json:"answer"`
		Got         *string           `json:"got"`
	} `json:"steps"`
}

// The conversations of the contract, so that this service means the same as the real one.
func TestStories(t *testing.T) {
	raw, err := os.ReadFile("../../../../docs/contracts/phones-v1/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var all struct {
		Keys    map[string]string `json:"keys"`
		Stories []story           `json:"stories"`
	}
	read := json.NewDecoder(bytes.NewReader(raw))
	if err := read.Decode(&all); err != nil {
		t.Fatal(err)
	}
	if len(all.Stories) < 9 {
		t.Fatalf("%d stories", len(all.Stories))
	}
	for _, one := range all.Stories {
		t.Run(one.Name, func(t *testing.T) { play(t, one, all.Keys) })
	}
}

func play(t *testing.T, one story, keys map[string]string) {
	s := New()
	defer s.Close()
	s.Most = 1000
	addresses, orders := map[int]string{}, map[int]string{}
	if len(one.Steps) == 0 {
		t.Fatal("no steps")
	}
	for i, step := range one.Steps {
		at := fmt.Sprintf("step %d, %s", i+1, step.Call)
		if step.Open > 0 {
			if len(addresses) != step.Open-1 || !step.Forced && step.Open > 1 && s.Done() == "" {
				t.Fatalf("%s: this opening cannot be made now", at)
			}
			if step.WithVersion > 0 {
				addresses[step.Open], orders[step.Open] = s.OpenWith(step.WithVersion)
			} else {
				addresses[step.Open], orders[step.Open] = s.Open()
			}
			continue
		}
		of := max(step.Of, 1)
		key := map[string]string{"order": orders[of], "own": keys["own"], "second": keys["second"], "other": strings.Repeat("x", 43)}[step.Key]
		method, path, ok := strings.Cut(step.Call, " ")
		if key == "" || !ok || addresses[of] == "" {
			t.Fatalf("%s: a step that nobody can play", at)
		}
		body := []byte(strings.Repeat(step.Package, max(step.Times, 1)))
		headers := map[string]string{"Authorization": "Bearer " + key}
		if method == "PUT" {
			headers["X-Iogrid-Sha256"] = hash(body)
		} else if step.Body != nil {
			body, _ = json.Marshal(step.Body)
		}
		maps.Copy(headers, step.Headers)
		if step.Cut > 0 {
			cut(t, s, addresses[of]+path, headers, body, step.Cut)
			continue
		}
		req, err := http.NewRequest(method, addresses[of]+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		for name, value := range headers {
			req.Header.Set(name, value)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", at, err)
		}
		got, err := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if err != nil || res.StatusCode != step.Status {
			t.Fatalf("%s: %d and not %d: %s %v", at, res.StatusCode, step.Status, got, err)
		}
		if step.Got != nil && string(got) != *step.Got {
			t.Errorf("%s: the package is %q", at, got)
		}
		if step.Answer != nil {
			var is map[string]any
			if err := json.Unmarshal(got, &is); err != nil {
				t.Fatalf("%s: %q is no answer", at, got)
			}
			compare(t, at, is, step.Answer)
		}
	}
}

func compare(t *testing.T, at string, is, want map[string]any) {
	for name, value := range want {
		have, there := is[name]
		inner, deep := value.(map[string]any)
		its, too := have.(map[string]any)
		switch {
		case !there:
			t.Errorf("%s: %s is not in the answer", at, name)
		case value == "any":
		case deep && too:
			compare(t, at, its, inner)
		case !reflect.DeepEqual(have, value):
			t.Errorf("%s: %s is %v and not %v", at, name, have, value)
		}
	}
}

// cut sends a part of a package, and is gone.
func cut(t *testing.T, s *Service, address string, headers map[string]string, body []byte, after int) {
	conn, err := net.Dial("tcp", s.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	_, path, _ := strings.Cut(address, s.Listener.Addr().String())
	head := fmt.Sprintf("PUT %s HTTP/1.1\r\nHost: made-up\r\nContent-Length: %d\r\n", path, len(body))
	for name, value := range headers {
		head += name + ": " + value + "\r\n"
	}
	before := len(s.Calls())
	_, err = conn.Write(append([]byte(head+"\r\n"), body[:after]...))
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(10 * time.Second); len(s.Calls()) == before; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the service does not notice that the line has broken")
		}
	}
}
