package direct

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// A home gets a question and nothing about whoever asks.
func TestWhatAHomeGetsOfAQuestion(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7071/v1/chat/completions?user=somebody", strings.NewReader("{}"))
	for name, value := range map[string]string{
		"Authorization": "Bearer key", "Cookie": "session=somebody", "User-Agent": "somebody", "X-Forwarded-For": "192.0.2.1",
		"Api-Key": "key", "Content-Type": "application/json; somebody",
	} {
		r.Header.Set(name, value)
	}
	r.Host = "localhost"
	var sent bytes.Buffer
	if err := bare(r, 7).Write(&sent); err != nil {
		t.Fatal(err)
	}
	const all = "POST /v1/chat/completions HTTP/1.1\r\nHost: localhost\r\nContent-Length: 2\r\nContent-Type: application/json\r\nIogrid-Call: 7\r\n\r\n{}"
	if sent.String() != all {
		t.Errorf("%q", sent.String())
	}
}

// Nor does it say so in its body, whichever way it goes.
func TestAQuestionNamesNobody(t *testing.T) {
	const kept = `{"messages":[{"content":"user","role":"user"}],"model":"small"}`
	for question, want := range map[string]string{
		`{"model":"small","user":"somebody","metadata":{"a":"somebody"},"safety_identifier":"somebody","prompt_cache_key":"somebody","messages":[{"content":"user","role":"user"}]}`: kept,
		` {"model":"small"}`: ` {"model":"small"}`, "no JSON": "no JSON", "[1]": "[1]", "null": "null",
	} {
		var went string
		door := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			went = string(raw)
		}))
		at, _ := url.Parse(door.URL + "/v1/ai")
		ai := httptest.NewServer(&LocalAI{Door: at, Connect: func(string) (*End, error) { return nil, ErrRefused }})
		answer, err := http.Post(ai.URL+chatPath, "application/json", strings.NewReader(question)) //nolint:gosec,noctx // ours
		if err != nil {
			t.Fatal(err)
		}
		said, _ := io.ReadAll(answer.Body)
		_ = answer.Body.Close()
		ai.Close()
		door.Close()
		if went != want {
			t.Errorf("%s: %s, and the answer is %s %s", question, went, answer.Status, said)
		}
	}
}
