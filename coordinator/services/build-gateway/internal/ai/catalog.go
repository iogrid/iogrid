package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/programs"
)

// readyRuns gathers the copies that offer model m, honouring a workspace's OnlyOn restriction. It is the
// first half of both pick() and serving(): which copies exist, before liveness and load are weighed.
func (d *Door) readyRuns(ctx context.Context, workspaceID string, m Model) []programs.Run {
	var runs []programs.Run
	for _, program := range d.Programs[m.Name] {
		some, err := d.Directory.Ready(ctx, d.Workspace, program)
		if err != nil {
			d.Logger.ErrorContext(ctx, "the copies of a model are not known", "model", m.Name, "error", err.Error())
		}
		runs = append(runs, some...)
	}
	only := d.OnlyOn[strings.ToLower(workspaceID)] // none: then it has no computer, and no model is ready for it
	return slices.DeleteFunc(runs, func(r programs.Run) bool { return !slices.Contains(only, strings.ToLower(r.ProviderID)) })
}

// serving says whether a trusted, connected computer offers model m to this workspace right now — the same
// test pick uses to choose one, without taking a place or waking a cold line, so it is cheap and free.
func (d *Door) serving(ctx context.Context, workspaceID string, m Model) bool {
	for _, run := range d.readyRuns(ctx, workspaceID, m) {
		if !d.Lines.Alive(run.ProviderID) {
			continue
		}
		if pc, err := d.computer(ctx, run.ProviderID); err == nil && pc.Checked && pc.Owner != "" {
			return true
		}
	}
	return false
}

// modelInfo is one row of GET /v1/ai/models: OpenAI's shape plus ioGrid's "ready", so a caller can see which
// models exist and which one a call would reach right now, without a call that costs.
type modelInfo struct {
	ID     string   `json:"id"`
	Object string   `json:"object"`
	Kind   string   `json:"kind"`
	Ready  bool     `json:"ready"`
	Voices []string `json:"voices,omitempty"`
}

// models is GET /v1/ai/models: the models this installation offers, each with whether a computer serves it
// now. It needs a key (so the model topology is not public) but is never charged.
func (d *Door) models(w http.ResponseWriter, r *http.Request) {
	who, no := d.customer(r)
	if no != nil {
		no.write(w)
		return
	}
	list := []modelInfo{}
	for _, m := range Models {
		if len(d.Programs[m.Name]) == 0 {
			continue // not offered on this installation
		}
		list = append(list, modelInfo{
			ID:     m.Name,
			Object: "model",
			Kind:   string(m.Kind),
			Ready:  d.serving(r.Context(), who.WorkspaceID, m),
			Voices: m.Voices,
		})
	}
	body, _ := json.Marshal(struct {
		Object string      `json:"object"`
		Data   []modelInfo `json:"data"`
	}{"list", list})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	_, _ = w.Write(body)
}
