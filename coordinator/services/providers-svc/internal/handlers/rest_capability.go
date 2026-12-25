// rest_capability.go implements the REST shim the Rust daemon POSTs to on
// startup to refresh its providers-svc capability record (#746).
//
// ## Why this exists
//
// The daemon's only providers-svc write used to be the one-shot pairing
// handshake (`POST /api/v1/providers/pair`), which carries the CSR +
// display name but NO capabilities — the row is created with
// supported_types={}, ios_build_enabled=false, platform=NULL. Nothing
// refreshed the capabilities afterwards: the dispatch stream advertises
// them to workloads-svc (so dispatch works) and StreamHeartbeats only
// bumps last_seen_at. So a Mac that gains iOS-build capability after first
// pairing (Xcode installed later) stayed `ios_build_enabled=false` in the
// admin / provider dashboard forever.
//
// This shim lets the daemon push its live capability snapshot on every
// startup. RegistrationHandler.report stores it, as it does for the Connect
// `UpdateCapabilityInventory` RPC.
//
// ## What the machine is
//
// Pairing does not say it either, so the same report carries it: system,
// processor, memory and the version of the program (HostFacts). It is what the
// machine says of itself and only shown, to its owner and to operations.
// Nothing may be decided by it.
package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"connectrpc.com/connect"
	"github.com/go-chi/chi/v5"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
)

// capabilityRESTRequest mirrors the daemon's CapabilityReportBody serde
// shape (daemon/crates/core/src/capability_report.rs).
type capabilityRESTRequest struct {
	// SupportedTypes are workload slugs the daemon can run right now,
	// e.g. ["BANDWIDTH", "IOS_BUILD"]. Mapped to the proto WorkloadType
	// enum via slugToWorkloadType (case-insensitive there).
	SupportedTypes []string `json:"supported_types"`
	// GPUEnabled / IOSBuildEnabled are the per-capability booleans the
	// daemon derived from its slug list. Carried explicitly so the server
	// doesn't re-derive them (the daemon is the source of truth for what
	// it will actually accept).
	GPUEnabled      bool `json:"gpu_enabled"`
	IOSBuildEnabled bool `json:"ios_build_enabled"`
	// HostMacosVersion is the host macOS MAJOR version (14 = Sonoma, 15 =
	// Sequoia); 0 = unknown / not macOS.
	HostMacosVersion uint32 `json:"host_macos_version"`
	// AndroidBuildEnabled: the owner has said yes to builds of Android apps, apart from iOS. A
	// program sends it only where it is so.
	AndroidBuildEnabled bool `json:"android_build_enabled"`
	// Nil if the report has none of them: programs before 0.1.4 do not say them.
	*HostFacts
}

// HostFacts mirrors the daemon's struct of that name
// (daemon/crates/core/src/host.rs). A test compares the two.
type HostFacts struct {
	Platform        string `json:"platform"`     // macos, linux or windows
	Architecture    string `json:"architecture"` // arm64 or amd64
	OSVersion       string `json:"os_version"`
	DaemonVersion   string `json:"daemon_version"`
	TotalMemoryMiB  uint64 `json:"total_memory_mib"`
	CPUModel        string `json:"cpu_model"`
	CPULogicalCores uint32 `json:"cpu_logical_cores"`
}

// What a machine may say of itself. The bounds are far above every real one: they
// keep nonsense off the pages that show it, and inside of what the columns hold.
const (
	maxFactLen      = 128
	maxMemoryMiB    = 64 << 20 // 64 TiB
	maxLogicalCores = 4096
	maxMacosVersion = 999
)

func (in *capabilityRESTRequest) check() error {
	if in.HostMacosVersion > maxMacosVersion {
		return fmt.Errorf("host_macos_version: at most %d", maxMacosVersion)
	}
	f := in.HostFacts
	if f == nil {
		return nil
	}
	for _, text := range []struct{ name, value string }{
		{"platform", f.Platform},
		{"architecture", f.Architecture},
		{"os_version", f.OSVersion},
		{"daemon_version", f.DaemonVersion},
		{"cpu_model", f.CPUModel},
	} {
		// Letters that turn the direction of a line around are not printable either.
		hidden := func(r rune) bool { return !unicode.IsPrint(r) }
		if utf8.RuneCountInString(text.value) > maxFactLen || strings.ContainsFunc(text.value, hidden) {
			return fmt.Errorf("%s: at most %d printable characters", text.name, maxFactLen)
		}
	}
	if f.TotalMemoryMiB > maxMemoryMiB {
		return fmt.Errorf("total_memory_mib: at most %d", maxMemoryMiB)
	}
	if f.CPULogicalCores > maxLogicalCores {
		return fmt.Errorf("cpu_logical_cores: at most %d", maxLogicalCores)
	}
	return nil
}

// putInto changes what the report says and leaves the rest, such as the GPUs.
func (f *HostFacts) putInto(h *store.HostInfo) {
	// A name that this version does not know counts as none, as for the kinds of work.
	h.Platform = platformToStore(platformToProto(store.Platform(f.Platform)))
	h.Architecture = archToStore(archToProto(f.Architecture))
	h.OSVersion = strings.TrimSpace(f.OSVersion)
	h.DaemonVersion = strings.TrimSpace(f.DaemonVersion)
	h.TotalMemoryMiB = f.TotalMemoryMiB
	h.CPUModel = strings.TrimSpace(f.CPUModel)
	h.CPULogicalCores = f.CPULogicalCores
}

// CapabilityReportREST upserts a paired provider's capability record from
// the daemon's flat JSON shape. Mounted at
// `POST /api/v1/providers/{id}/capabilities`. The {id} path param is the
// provider id assigned at pairing. Returns 4xx on validation errors and
// 5xx on internal failures; the body is always a {"error":"..."} envelope
// on failure (matching rest_pair.go).
func (h *RegistrationHandler) CapabilityReportREST(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	providerID := chi.URLParam(r, "id")
	if providerID == "" {
		writeJSONError(w, http.StatusBadRequest, "provider id required in path")
		return
	}

	var in capabilityRESTRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeBodyError(w, err)
		return
	}
	if err := in.check(); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	// The daemon sends UPPER-case slugs ("BANDWIDTH", "IOS_BUILD") from
	// eligible_workload_types(). Unknown slugs are dropped rather than failing
	// the whole request — forward-compat with a newer daemon that advertises a
	// type this server build doesn't know yet.
	can := store.Capability{
		SupportedTypes:   make([]string, 0, len(in.SupportedTypes)),
		GPUEnabled:       in.GPUEnabled,
		IOSBuildEnabled:  in.IOSBuildEnabled,
		HostMacosVersion: in.HostMacosVersion,

		AndroidBuildEnabled: in.AndroidBuildEnabled,
	}
	for _, s := range in.SupportedTypes {
		s = strings.ToLower(strings.TrimSpace(s))
		known := slugToWorkloadType(s) != commonv1.WorkloadType_WORKLOAD_TYPE_UNSPECIFIED
		if known && !slices.Contains(can.SupportedTypes, s) {
			can.SupportedTypes = append(can.SupportedTypes, s)
		}
	}
	host := func(is *store.HostInfo) {
		if in.HostFacts == nil {
			// An older program runs there now, and does not say which one.
			is.DaemonVersion = ""
			return
		}
		in.putInto(is)
	}

	if _, err := h.report(r.Context(), providerID, can, host); err != nil {
		var ce *connect.Error
		if errors.As(err, &ce) {
			writeJSONError(w, connectCodeToHTTP(ce.Code()), ce.Message())
			return
		}
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}
