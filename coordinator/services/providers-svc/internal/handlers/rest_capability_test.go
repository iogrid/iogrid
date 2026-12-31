package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
)

// postCapabilities is a small helper that drives CapabilityReportREST with
// the chi {id} URL param wired up (httptest.NewRequest doesn't run the
// router, so the param has to be injected into the request context).
func postCapabilities(t *testing.T, h *RegistrationHandler, providerID string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost,
		"/api/v1/providers/"+providerID+"/capabilities", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", providerID)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	rr := httptest.NewRecorder()
	h.CapabilityReportREST(rr, req)
	return rr
}

// #746: a Mac that paired BEFORE Xcode was installed has an empty
// capability record. Its startup capability POST must flip
// ios_build_enabled=true + populate supported_types + host_macos_version,
// so the admin / provider dashboard stops under-reporting it.
func TestCapabilityReportREST_RefreshesStaleRecord(t *testing.T) {
	h := newTestHandler(t)
	ctx := context.Background()

	// A provider paired with NO capabilities (the real post-pairing state).
	p := &store.Provider{
		ID:          "22222222-2222-2222-2222-222222222222",
		OwnerUserID: "11111111-1111-1111-1111-111111111111",
		DisplayName: "Studio-Mac-mini-2",
		Capabilities: store.Capability{
			SupportedTypes: []string{}, // empty == stale
		},
	}
	if err := h.Store.CreateProvider(ctx, p); err != nil {
		t.Fatalf("seed provider: %v", err)
	}

	rr := postCapabilities(t, h, p.ID, map[string]any{
		"supported_types":       []string{"BANDWIDTH", "IOS_BUILD", "ANDROID_BUILD"},
		"gpu_enabled":           false,
		"ios_build_enabled":     true,
		"android_build_enabled": true,
		"host_macos_version":    14,
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("status: want 200, got %d body=%s", rr.Code, rr.Body.String())
	}

	got, err := h.Store.GetProvider(ctx, p.ID)
	if err != nil {
		t.Fatalf("get provider: %v", err)
	}
	if !got.Capabilities.IOSBuildEnabled {
		t.Fatal("ios_build_enabled must be true after capability report")
	}
	if !got.Capabilities.AndroidBuildEnabled || !providerToProto(got).GetCapabilities().GetAndroidBuildEnabled() {
		t.Fatal("android_build_enabled must be true after capability report")
	}
	if got.Capabilities.HostMacosVersion != 14 {
		t.Fatalf("host_macos_version = %d, want 14", got.Capabilities.HostMacosVersion)
	}
	wantTypes := map[string]bool{"bandwidth": true, "ios_build": true, "android_build": true}
	if len(got.Capabilities.SupportedTypes) != len(wantTypes) {
		t.Fatalf("supported_types = %v, want bandwidth+ios_build", got.Capabilities.SupportedTypes)
	}
	for _, s := range got.Capabilities.SupportedTypes {
		if !wantTypes[s] {
			t.Fatalf("unexpected supported type %q in %v", s, got.Capabilities.SupportedTypes)
		}
	}
}

// facts is what a Mac reports, in the words of the daemon's HostFacts.
func facts() map[string]any {
	return map[string]any{
		"supported_types":    []string{"BANDWIDTH", "IOS_BUILD"},
		"gpu_enabled":        false,
		"ios_build_enabled":  true,
		"host_macos_version": 26,
		"platform":           "macos",
		"architecture":       "arm64",
		"os_version":         "macOS 26.5.1 Tahoe",
		"daemon_version":     "0.1.4",
		"total_memory_mib":   16384,
		"cpu_model":          "Apple M1",
		"cpu_logical_cores":  8,
		"model":              "Mac16,10",
	}
}

func machine(t *testing.T, h *RegistrationHandler) *store.Provider {
	t.Helper()
	p := &store.Provider{
		OwnerUserID: "11111111-1111-1111-1111-111111111111",
		HostInfo:    store.HostInfo{GPUModels: []string{"a GPU"}, TartAvailable: true},
	}
	if err := h.Store.CreateProvider(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCapabilityReportREST_TellsWhatTheMachineIs(t *testing.T) {
	h := newTestHandler(t)
	id := machine(t, h).ID
	host := func() store.HostInfo {
		t.Helper()
		p, err := h.Store.GetProvider(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		return p.HostInfo
	}
	want := store.HostInfo{
		Platform: store.PlatformMacOS, Architecture: "arm64", OSVersion: "macOS 26.5.1 Tahoe",
		DaemonVersion: "0.1.4", TotalMemoryMiB: 16384, CPUModel: "Apple M1", CPULogicalCores: 8, Model: "Mac16,10",
		// The report does not speak of these.
		GPUModels: []string{"a GPU"}, TartAvailable: true,
	}
	report := func(change map[string]any) {
		t.Helper()
		body := facts()
		for name, value := range change {
			body[name] = value
		}
		if rr := postCapabilities(t, h, id, body); rr.Code != http.StatusOK {
			t.Fatalf("status %d, %s", rr.Code, rr.Body)
		}
	}

	report(map[string]any{"cpu_model": " Apple M1 "})
	if got := host(); !reflect.DeepEqual(got, want) {
		t.Errorf("stored %+v\nwant   %+v", got, want)
	}

	// A program before 0.1.4 says nothing of this. The machine is still the same.
	old := facts()
	for _, name := range factNames() {
		delete(old, name)
	}
	if rr := postCapabilities(t, h, id, old); rr.Code != http.StatusOK {
		t.Fatalf("an older program: %d, %s", rr.Code, rr.Body)
	}
	want.DaemonVersion = ""
	if got := host(); !reflect.DeepEqual(got, want) {
		t.Errorf("after an older program %+v\nwant %+v", got, want)
	}

	report(map[string]any{"platform": "plan9", "architecture": "riscv64"})
	if got := host(); got.Platform != "" || got.Architecture != "" || got.CPUModel != "Apple M1" {
		t.Errorf("a system that nobody knows here: %+v", got)
	}
}

// The model comes from a computer of somebody. What is none of ours is not kept, and costs nothing else.
func TestCapabilityReportREST_Model(t *testing.T) {
	h := newTestHandler(t)
	id := machine(t, h).ID
	for said, want := range map[any]string{
		"Mac16,10":                "Mac16,10",
		"MacBookPro16,1":          "MacBookPro16,1",
		"laptop":                  "laptop",
		strings.Repeat("M", 32):   strings.Repeat("M", 32),
		nil:                       "", // an older program
		"":                        "",
		strings.Repeat("M", 33):   "",
		"Mac16,10\n":              "",
		"<img src=x>":             "",
		"Mаc16,10":                "", // the second letter is a Russian one
		"SERIAL-1 of my computer": "",
	} {
		body := facts()
		if body["model"] = said; said == nil {
			delete(body, "model")
		}
		if rr := postCapabilities(t, h, id, body); rr.Code != http.StatusOK {
			t.Fatalf("%q: status %d, %s", said, rr.Code, rr.Body)
		}
		p, err := h.Store.GetProvider(context.Background(), id)
		if err != nil || p.HostInfo.Model != want || p.HostInfo.CPUModel != "Apple M1" {
			t.Errorf("%q: stored %+v, %v", said, p.HostInfo, err)
		}
		// So the lists of its owner and of the administrator have it, and the other way in is as strict.
		shown := providerToProto(p).GetHostInfo()
		if shown.GetModel() != want {
			t.Errorf("%q: shown %q", said, shown.GetModel())
		}
		if text, ok := said.(string); ok {
			if shown.Model = text; hostInfoFromProto(shown).Model != want {
				t.Errorf("%q came in the other way", said)
			}
		}
	}
}

func TestCapabilityReportREST_ProgramsAndCards(t *testing.T) {
	h := newTestHandler(t)
	id := machine(t, h).ID
	report := func(body map[string]any, want int) *store.Provider {
		t.Helper()
		if rr := postCapabilities(t, h, id, body); rr.Code != want {
			t.Fatalf("status %d, %s", rr.Code, rr.Body)
		}
		p, err := h.Store.GetProvider(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	// Each of these alone is no yes to programs.
	body := facts()
	body["android_build_enabled"], body["internet_enabled"] = true, true
	if can := report(body, http.StatusOK).Capabilities; can.ProgramEnabled || can.InternetEnabled {
		t.Errorf("nobody has said yes to programs: %+v", can)
	}

	cards := []map[string]any{
		{"name": "NVIDIA GeForce RTX 3060", "memory_mib": 12288, "driver": "550.90.12", "cannot": ""},
		{"name": "an old one", "memory_mib": 2048, "driver": "390.1", "cannot": "Please update the driver."},
	}
	body["program_enabled"], body["cards"] = true, cards
	p := report(body, http.StatusOK)
	want := []store.Card{
		{Name: "NVIDIA GeForce RTX 3060", MemoryMiB: 12288, Driver: "550.90.12"},
		{Name: "an old one", MemoryMiB: 2048, Driver: "390.1", Cannot: "Please update the driver."},
	}
	if !reflect.DeepEqual(p.HostInfo.Cards, want) || !p.Capabilities.ProgramEnabled || !p.Capabilities.InternetEnabled {
		t.Errorf("stored %+v, %+v", p.HostInfo.Cards, p.Capabilities)
	}
	shown := providerToProto(p)
	if got := shown.GetHostInfo().GetCards(); len(got) != 2 || got[1].GetCannot() != "Please update the driver." || got[0].GetMemoryMib() != 12288 {
		t.Errorf("shown %v", got)
	}
	if can := shown.GetCapabilities(); !can.GetProgramEnabled() || !can.GetInternetEnabled() {
		t.Errorf("shown %v", can)
	}
	if got := shown.GetHostInfo().GetGpuModels(); !slices.Equal(got, []string{want[0].Name, want[1].Name}) {
		t.Errorf("names of the cards: %v", got)
	}
	if back := hostInfoFromProto(shown.GetHostInfo()); !reflect.DeepEqual(back.Cards, want) {
		t.Errorf("there and back: %+v", back.Cards)
	}

	for name, change := range map[string]func(map[string]any){
		"no name":        func(c map[string]any) { c["name"] = "" },
		"a hidden sign":  func(c map[string]any) { c["driver"] = "1\u202e2" },
		"a long story":   func(c map[string]any) { c["cannot"] = strings.Repeat("x", 401) },
		"too much of it": func(c map[string]any) { c["memory_mib"] = 64<<20 + 1 },
		"another word":   func(c map[string]any) { c["uuid"] = "GPU-1" },
	} {
		card := map[string]any{"name": "a card", "memory_mib": 1, "driver": "1", "cannot": ""}
		change(card)
		body["cards"] = []map[string]any{card}
		if p := report(body, http.StatusBadRequest); len(p.HostInfo.Cards) != 2 {
			t.Errorf("%s: something of it was stored: %+v", name, p.HostInfo.Cards)
		}
	}
	body["cards"] = make([]map[string]any, 17)
	report(body, http.StatusBadRequest)

	// Switched off again, or an older program: no card is offered any more.
	if p := report(facts(), http.StatusOK); p.HostInfo.Cards != nil || p.Capabilities.ProgramEnabled {
		t.Errorf("still there: %+v, %+v", p.HostInfo.Cards, p.Capabilities)
	}
}

// The words of a card are those of the daemon, or the service refuses the whole report.
func TestCardsAreThoseOfTheDaemon(t *testing.T) {
	source, err := os.ReadFile("../../../../../daemon/crates/core/src/capability_report.rs")
	if err != nil {
		t.Fatal(err)
	}
	_, after, _ := strings.Cut(string(source), "pub struct Card {")
	fields, _, _ := strings.Cut(after, "\n}")
	var daemon, ours []string
	for _, m := range regexp.MustCompile(`(?m)^    pub (\w+):`).FindAllStringSubmatch(fields, -1) {
		daemon = append(daemon, m[1])
	}
	for _, f := range reflect.VisibleFields(reflect.TypeFor[store.Card]()) {
		ours = append(ours, f.Tag.Get("json"))
	}
	if len(daemon) == 0 || !slices.Equal(daemon, ours) {
		t.Errorf("the daemon sends %v, this service knows %v", daemon, ours)
	}
}

func TestCapabilityReportREST_RefusesWhatNoMachineIs(t *testing.T) {
	h := newTestHandler(t)
	id := machine(t, h).ID
	for name, values := range map[string][]any{
		"platform":           {strings.Repeat("m", 129)},
		"architecture":       {"arm64\n"},
		"os_version":         {strings.Repeat("ö", 129), "macOS\u0000 26", 26},
		"daemon_version":     {"0.1.4\u202e4.1.0"},
		"cpu_model":          {strings.Repeat("M", 129), "Apple\tM1"},
		"total_memory_mib":   {64<<20 + 1, uint64(1) << 63, -1},
		"cpu_logical_cores":  {4097, uint64(1) << 31, -1},
		"host_macos_version": {1000, uint64(1) << 31},
	} {
		for _, value := range values {
			body := facts()
			body[name] = value
			rr := postCapabilities(t, h, id, body)
			if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), name) {
				t.Errorf("%s = %v: %d %s, want 400 and the name of the field", name, value, rr.Code, rr.Body)
			}
		}
	}
	p, err := h.Store.GetProvider(context.Background(), id)
	if err != nil || p.HostInfo.CPUModel != "" || p.Capabilities.IOSBuildEnabled {
		t.Errorf("something of a refused report was stored: %+v, %v", p, err)
	}

	// The most that is taken.
	body := facts()
	body["os_version"] = strings.Repeat("ö", 128)
	body["total_memory_mib"], body["cpu_logical_cores"] = 64<<20, 4096
	body["supported_types"] = []string{"IOS_BUILD", "ios_build", "IOS_BUILD", "a new one"}
	if rr := postCapabilities(t, h, id, body); rr.Code != http.StatusOK {
		t.Fatalf("status %d, %s", rr.Code, rr.Body)
	}
	p, _ = h.Store.GetProvider(context.Background(), id)
	if !slices.Equal(p.Capabilities.SupportedTypes, []string{"ios_build"}) {
		t.Errorf("kinds of work: %v, want each one once", p.Capabilities.SupportedTypes)
	}
}

func factNames() []string {
	var names []string
	for _, f := range reflect.VisibleFields(reflect.TypeFor[HostFacts]()) {
		names = append(names, f.Tag.Get("json"))
	}
	return names
}

// One name that only the daemon knows, and the service refuses the whole report. So it
// was with all seven.
func TestHostFactsAreThoseOfTheDaemon(t *testing.T) {
	source, err := os.ReadFile("../../../../../daemon/crates/core/src/host.rs")
	if err != nil {
		t.Fatal(err)
	}
	_, after, _ := strings.Cut(string(source), "pub struct HostFacts {")
	fields, _, _ := strings.Cut(after, "\n}")
	var daemon []string
	for _, m := range regexp.MustCompile(`(?m)^    pub (\w+):`).FindAllStringSubmatch(fields, -1) {
		daemon = append(daemon, m[1])
	}
	if ours := factNames(); len(daemon) == 0 || !slices.Equal(daemon, ours) {
		t.Errorf("the daemon sends %v, this service knows %v", daemon, ours)
	}
}

// An unknown provider id must 404 (the in-process UpdateCapabilityInventory
// loads the row first), not 500 or a silent no-op.
func TestCapabilityReportREST_UnknownProvider404(t *testing.T) {
	h := newTestHandler(t)
	rr := postCapabilities(t, h, "00000000-0000-0000-0000-0000000000ff", map[string]any{
		"supported_types":   []string{"BANDWIDTH"},
		"ios_build_enabled": false,
	})
	if rr.Code != http.StatusNotFound {
		t.Fatalf("status: want 404 for unknown provider, got %d body=%s", rr.Code, rr.Body.String())
	}
}

// Malformed JSON (or an unknown field) must 400 with the {"error":...}
// envelope, matching the pairing shim's contract.
func TestCapabilityReportREST_MalformedJSON400(t *testing.T) {
	h := newTestHandler(t)
	req := httptest.NewRequest(http.MethodPost,
		"/api/v1/providers/abc/capabilities", bytes.NewReader([]byte("{not json")))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", "abc")
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	rr := httptest.NewRecorder()
	h.CapabilityReportREST(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: want 400, got %d", rr.Code)
	}
}
