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
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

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
	// ProgramEnabled: the computer has a safe place for customers' programs and its owner lets it
	// work for others. InternetEnabled is his separate yes to the use of his line. Cards are its
	// graphics cards. A program sends all three only where it has the first.
	ProgramEnabled  bool         `json:"program_enabled"`
	InternetEnabled bool         `json:"internet_enabled"`
	Cards           []store.Card `json:"cards"`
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
	Model           string `json:"model"` // Mac16,10, or laptop, desktop or server
}

// What a machine may say of itself. The bounds are far above every real one: they
// keep nonsense off the pages that show it, and inside of what the columns hold.
const (
	maxFactLen      = 128
	maxMemoryMiB    = 64 << 20 // 64 TiB
	maxLogicalCores = 4096
	maxMacosVersion = 999
	maxCards        = 16
	maxSentenceLen  = 400 // why no program gets a card
)

// printable: at most so many characters, and none that hides or turns the direction of a line around.
func printable(name, value string, most int) error {
	hidden := func(r rune) bool { return !unicode.IsPrint(r) }
	if utf8.RuneCountInString(value) > most || strings.ContainsFunc(value, hidden) {
		return fmt.Errorf("%s: at most %d printable characters", name, most)
	}
	return nil
}

func checkCards(cards []store.Card) error {
	if len(cards) > maxCards {
		return fmt.Errorf("cards: at most %d", maxCards)
	}
	for _, c := range cards {
		if err := cmp.Or(
			printable("cards: name", c.Name, maxFactLen),
			printable("cards: driver", c.Driver, maxFactLen),
			printable("cards: cannot", c.Cannot, maxSentenceLen),
		); err != nil {
			return err
		}
		if c.Name == "" {
			return errors.New("cards: each one needs a name")
		}
		if c.MemoryMiB > maxMemoryMiB {
			return fmt.Errorf("cards: memory_mib: at most %d", maxMemoryMiB)
		}
	}
	return nil
}

func (in *capabilityRESTRequest) check() error {
	if in.HostMacosVersion > maxMacosVersion {
		return fmt.Errorf("host_macos_version: at most %d", maxMacosVersion)
	}
	if err := checkCards(in.Cards); err != nil {
		return err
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
		if err := printable(text.name, text.value, maxFactLen); err != nil {
			return err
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

var model = regexp.MustCompile(`^[A-Za-z0-9,]{1,32}$`)

// modelOf: whatever our programs do not say counts as none. The computer is drawn by its name then, and
// the rest of its report stands.
func modelOf(said string) string {
	if !model.MatchString(said) {
		return ""
	}
	return said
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
	h.Model = modelOf(f.Model)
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
		writeBodyError(w, r, err)
		return
	}
	if err := in.check(); err != nil {
		writeFailure(w, r, http.StatusBadRequest, err)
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
		ProgramEnabled:      in.ProgramEnabled,
		InternetEnabled:     in.ProgramEnabled && in.InternetEnabled,
	}
	for _, s := range in.SupportedTypes {
		s = strings.ToLower(strings.TrimSpace(s))
		known := slugToWorkloadType(s) != commonv1.WorkloadType_WORKLOAD_TYPE_UNSPECIFIED
		if known && !slices.Contains(can.SupportedTypes, s) {
			can.SupportedTypes = append(can.SupportedTypes, s)
		}
	}
	host := func(is *store.HostInfo) {
		// Only a computer that takes programs looks at its cards.
		is.Cards = nil
		if in.ProgramEnabled {
			is.Cards = in.Cards
			is.GPUModels = make([]string, 0, len(in.Cards))
			for _, c := range in.Cards {
				is.GPUModels = append(is.GPUModels, c.Name)
			}
		}
		if in.HostFacts == nil {
			// An older program runs there now, and does not say which one.
			is.DaemonVersion = ""
			return
		}
		in.putInto(is)
	}

	if _, err := h.report(r.Context(), providerID, can, host); err != nil {
		writePairingError(w, r, err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}
