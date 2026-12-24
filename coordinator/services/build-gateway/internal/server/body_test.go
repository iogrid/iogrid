package server_test

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

// An order that is late is answered in a way that the command takes for "ask again". A source
// and a result may take longer than an order.
func TestOrderThatIsLate(t *testing.T) {
	const limit = 300 * time.Millisecond
	ts, _ := newTestServer(t)
	ts.Config.Handler = sharedserver.BodyWithin(limit)(ts.Config.Handler)
	const order = `{"source":"upload","build_command":"make"}`
	got := submitted(t, ts, order)

	send := func(method, path, text string, headers map[string]string) (int, string) {
		body, in := io.Pipe()
		go func() {
			half := len(text) / 2
			_, _ = in.Write([]byte(text[:half]))
			time.Sleep(3 * limit)
			_, _ = in.Write([]byte(text[half:]))
			_ = in.Close()
		}()
		req, err := http.NewRequest(method, ts.URL+path, body)
		if err != nil {
			t.Fatal(err)
		}
		req.ContentLength = int64(len(text))
		req.Header.Set("Authorization", "Bearer api-key-pro")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, b := send("POST", "/v1/builds", order, nil); code != http.StatusRequestTimeout ||
		!strings.Contains(b, `"error":"late_body","message":"the body of the request did not arrive in time"`) {
		t.Errorf("a late order: %d %s", code, b)
	}
	url, _ := got["source_url"].(string)
	if code, b := send("PUT", url, "the code", map[string]string{"X-Iogrid-Sha256": sumOf("the code")}); code != http.StatusAccepted {
		t.Errorf("a source over a slow line: %d %s", code, b)
	}
	id, _ := got["build_id"].(string)
	if code, b := send("PUT", "/internal/v1/builds/"+id+"/artifacts/App.zip", emptyZip(), internalHeaders("X-Iogrid-Sha256", sumOf(emptyZip()),
		"X-Iogrid-Given-Back", "0", "X-Iogrid-Provider-Id", "the-mac", "X-Iogrid-Attempt-Id", "the-attempt")); code != http.StatusCreated {
		t.Errorf("a result over a slow line: %d %s", code, b)
	}
}
