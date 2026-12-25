package server

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1/workloadsv1connect"
)

// The report, the log and the files of a Mac are longer than what the other routes take, and
// Connect counts for itself. Above its limit a report is answered with 413, whether it says
// its length or not.
func TestGuard_SizeOfBodies(t *testing.T) {
	g := startGuarded(t, svcToken)
	long := strings.Repeat("x", 100<<10)
	mine := "/v1/providers/" + provA + "/assigned-workloads/" + attA
	for _, c := range []struct {
		method, path, token, body string
		want                      int
	}{
		{"POST", mine + "/status", g.credA, `{"status":"running","note":"` + long + `"}`, http.StatusOK},
		{"POST", mine + "/logs", g.credA, `{"stream":"stdout","lines":["` + long + `"]}`, http.StatusAccepted},
		{"PUT", mine + "/artifacts/App.ipa", g.credA, long, http.StatusOK},
		{"POST", workloadsv1connect.WorkloadSubmissionServiceListWorkloadsProcedure, svcToken, `{"unknown":"` + long + `"}`, http.StatusOK},
		{"POST", mine + "/unknown", g.credA, long, http.StatusRequestEntityTooLarge},
	} {
		if code, b := g.call(t, c.method, c.path, c.token, c.body); code != c.want {
			t.Errorf("%s %s: %d %.200s, want %d", c.method, c.path, code, b, c.want)
		}
	}
	// A daemon that is not paired is refused before its message is read.
	if code, _ := g.call(t, "POST", workloadsv1connect.WorkloadDispatchServiceDispatchProcedure, "", long); code == http.StatusRequestEntityTooLarge {
		t.Error("the stream of a daemon is counted")
	}

	for _, path := range []string{mine + "/status", mine + "/logs"} {
		body := `{"status":"` + strings.Repeat("x", 4<<20) + `"}`
		if code, b := g.call(t, "POST", path, g.credA, body); code != http.StatusRequestEntityTooLarge || !strings.Contains(b, "larger than 4096 KB") {
			t.Errorf("%s: %d %.200s", path, code, b)
		}
		req, err := http.NewRequest("POST", g.url+path, io.MultiReader(strings.NewReader(body))) // without a length
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+g.credA)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusRequestEntityTooLarge || string(b) != "the body of the request is larger than 4096 KB\n" {
			t.Errorf("%s without a length: %s %.200s", path, resp.Status, b)
		}
	}
	if code, b := g.call(t, "POST", mine+"/status", g.credA, "{"); code != http.StatusBadRequest || b != "invalid body\n" {
		t.Errorf("half a report: %d %s", code, b)
	}
}
