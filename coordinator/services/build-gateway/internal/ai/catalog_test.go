package ai

import (
	"encoding/json"
	"net/http"
	"testing"
)

// TestModelsEndpoint shows that GET /v1/ai/models lists the offered models, marks a model ready only while a
// trusted computer serves it, hides a model no computer here offers, and refuses a caller with no key.
func TestModelsEndpoint(t *testing.T) {
	w := newWorld(t, "zonos3-mini", func(http.ResponseWriter, *http.Request) {})

	ask := func() map[string]modelInfo {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, w.url+"/v1/ai/models", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+aKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /v1/ai/models: status %d", resp.StatusCode)
		}
		var out struct {
			Object string      `json:"object"`
			Data   []modelInfo `json:"data"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		if out.Object != "list" {
			t.Errorf("object = %q, want list", out.Object)
		}
		by := map[string]modelInfo{}
		for _, m := range out.Data {
			by[m.ID] = m
		}
		return by
	}

	// A trusted computer serves zonos3-mini: it is listed, ready, with its kind and voices.
	got := ask()
	m, ok := got["zonos3-mini"]
	if !ok {
		t.Fatal("zonos3-mini is not listed")
	}
	if !m.Ready {
		t.Error("zonos3-mini should be ready while a checked computer serves it")
	}
	if m.Object != "model" {
		t.Errorf("object = %q, want model", m.Object)
	}
	if m.Kind != string(Speech) {
		t.Errorf("kind = %q, want %q", m.Kind, Speech)
	}
	if len(m.Voices) == 0 {
		t.Error("a speech model should name its voices")
	}
	// A model this installation offers no computer for is not listed at all.
	if _, listed := got["cohere-transcribe-2.0"]; listed {
		t.Error("a model with no program on this installation must not be listed")
	}

	// The only computer goes away: the model stays listed but is no longer ready.
	w.homes[0].gone = true
	if ask()["zonos3-mini"].Ready {
		t.Error("zonos3-mini must not be ready once its only computer is gone")
	}

	// No key: 401, nothing leaked.
	req, err := http.NewRequest(http.MethodGet, w.url+"/v1/ai/models", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("no key: status %d, want 401", resp.StatusCode)
	}
}
