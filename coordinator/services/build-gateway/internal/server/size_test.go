package server_test

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// An order, a log and a file are longer than what the other routes take. Above its limit each
// is answered with 413 and the code that the command knows, whether it says its length or not.
func TestBodies_HowLarge(t *testing.T) {
	ts, _ := newTestServer(t)
	order := func(n int) string {
		return `{"source":"upload","build_command":"make","env_vars":{"A":"` + strings.Repeat("x", n) + `"}}`
	}
	got := submitted(t, ts, order(200<<10))
	id, _ := got["build_id"].(string)
	url, _ := got["source_url"].(string)
	in := "/internal/v1/builds/" + id
	// Go writes a line of angle brackets six times as long into JSON as it came.
	lines, err := json.Marshal(map[string]any{"stream": "stdout", "lines": slices.Repeat([]string{strings.Repeat("<", 60<<10)}, 4)})
	if err != nil || len(lines) < 1<<20 {
		t.Fatal(len(lines), err)
	}
	long := strings.Repeat("x", 100<<10)
	expect(t, ts, 202, "PUT", url, "api-key-pro", long, map[string]string{"X-Iogrid-Sha256": sumOf(long)})
	expect(t, ts, 200, "POST", in+"/status", "", `{"status":"running","note":"`+long+`"}`, internalHeaders())
	expect(t, ts, 202, "POST", in+"/logs", "", string(lines), internalHeaders())
	expect(t, ts, 201, "PUT", in+"/artifacts/App.txt", "", long, internalHeaders("X-Iogrid-Sha256", sumOf(long)))

	const mb = `"error":"too_large","message":"the body of the request is larger than `
	for _, c := range []struct{ path, key, body, words string }{
		{"/v1/builds", "api-key-pro", order(1 << 20), mb + "1024 KB"},
		{in + "/logs", "", `{"lines":["` + strings.Repeat("x", 4<<20) + `"]}`, mb + "4096 KB"},
		{in + "/status", "", `{"note":"` + strings.Repeat("x", 4<<20) + `"}`, mb + "4096 KB"},
		{in + "/heartbeat", "", long, mb + "64 KB"},
	} {
		if b, _ := expect(t, ts, 413, "POST", c.path, c.key, c.body, internalHeaders()); !strings.Contains(b, c.words) {
			t.Errorf("%s: %s", c.path, b)
		}
		req, err := http.NewRequest("POST", ts.URL+c.path, io.MultiReader(strings.NewReader(c.body))) // without a length
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+c.key)
		req.Header.Set("X-Iogrid-Dispatch-Token", dispatchToken)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusRequestEntityTooLarge || !strings.Contains(string(b), c.words) {
			t.Errorf("%s without a length: %s %s", c.path, resp.Status, b)
		}
	}
}
