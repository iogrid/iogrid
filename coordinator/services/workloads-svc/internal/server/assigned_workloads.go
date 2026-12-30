package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/dispatcher"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/handlers"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

// The calls of a Mac about its builds. The contract is in docs/adr/0003-ios-build-delivery.md,
// and for Android in docs/contracts/builds-v1.

const (
	// maxJSON limits the body of a status report or of a batch of log lines. The program on a
	// Mac sends up to 320 KB of lines at once, some of them escaped, and a note as long as it is.
	maxJSON = 4 << 20
	// maxMeasured limits what a Mac says about the machine that it has built with.
	maxMeasured = 32 << 10
)

// bodyError answers a request whose body cannot be read.
func bodyError(w http.ResponseWriter, r *http.Request, err error) {
	if status := sharedserver.BodyStatus(err); status != http.StatusBadRequest {
		fault.Text(w, r, status, err)
		return
	}
	http.Error(w, "invalid body", http.StatusBadRequest)
}

// macFromQuery reads what the Mac says about itself in its poll. A program from
// before protocol 2 says nothing. All of it must fit into the database.
func macFromQuery(providerID string, q url.Values) store.Mac {
	m := store.Mac{ProviderID: providerID, Native: q.Get("runner") == "native"}
	m.Protocol, _ = strconv.Atoi(q.Get("protocol"))
	m.MaxBuilds, _ = strconv.Atoi(q.Get("max_builds"))
	m.Protocol, m.MaxBuilds = min(max(m.Protocol, 0), 1000), min(max(m.MaxBuilds, 0), 1000)
	m.CannotBuild, m.CannotFetch = ownWords(q.Get("cannot_build")), ownWords(q.Get("cannot_fetch"))
	m.Images, m.CannotStart = imageNames(q.Get("images")), imageNames(q.Get("cannot_start"))
	// Missing is iOS, for good: a program from before Android says nothing. An empty list
	// is one that takes nothing.
	m.Platforms = []string{store.PlatformIOS}
	if q.Has("platforms") {
		m.Platforms = []string{}
		for _, p := range strings.Split(q.Get("platforms"), ",") {
			if slices.Contains(store.Platforms, p) && !slices.Contains(m.Platforms, p) {
				m.Platforms = append(m.Platforms, p)
			}
		}
	}
	m.Renews = q.Get("renews") == "true"
	m.OffDone = -1
	if done, err := strconv.ParseInt(q.Get("off_done"), 10, 64); err == nil {
		m.OffDone = max(done, 0)
	}
	m.SaysMemory = q.Has("memory_mib")
	m.MemoryMiB, m.MachinesMiB = mebibytes(q.Get("memory_mib")), mebibytes(q.Get("machines_mib"))
	m.Program = store.Offer{
		CPUs: min(mebibytes(q.Get("program_cpus")), 4096), MemoryMiB: mebibytes(q.Get("program_memory_mib")),
		CardMemoryMiB: mebibytes(q.Get("program_card_memory_mib")), DiskMiB: min(max(atoi(q.Get("program_disk_mib")), 0), maxDiskMiB),
		Internet: q.Get("program_internet") == "true", Guard: min(max(atoi(q.Get("program_guard")), 0), 1000), AI: models(q.Get("ai")),
		OnlyEnds: q.Get("program_stays") == "false",
	}
	if p := q.Get("processor"); p == "amd64" || p == "arm64" {
		m.Program.Processor = p
	}
	if q.Has("runs") {
		// More than it can have here, and what is no attempt of its own means nothing.
		m.Runs = append([]string{}, strings.SplitN(q.Get("runs"), ",", maxRuns)...)
	}
	return m
}

// atoi is 0 for what is no number.
func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

// mebibytes is 0 for what is no number.
func mebibytes(s string) int { return min(max(atoi(s), 0), maxMemoryMiB) }

// maxMemoryMiB is more than any Mac has, and maxDiskMiB as much as the database takes.
const (
	maxMemoryMiB = 16 << 20
	maxDiskMiB   = 1<<31 - 1
)

// maxImages is more than fit on a Mac.
const maxImages = 50

// maxRuns is more than a computer has at a time.
const maxRuns = 1000

var aModel = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,63}$`)

// models are the names of models of ours that a computer could begin with.
func models(list string) (out []string) {
	for _, name := range strings.Split(list, ",") {
		if aModel.MatchString(name) && len(out) < maxImages {
			out = append(out, name)
		}
	}
	return out
}

func imageNames(list string) (out []string) {
	for _, image := range strings.Split(list, ",") {
		if image = ownWords(image); image != "" && len(out) < maxImages {
			out = append(out, image)
		}
	}
	return out
}

// ownWords is a text from a Mac, short and on one line.
func ownWords(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == unicode.ReplacementChar {
			return ' '
		}
		return r
	}, s)
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300])
	}
	return s
}

// shortened is a text of several lines from a Mac, as the database takes it.
func shortened(s string, limit int) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "")
	if len(s) > limit {
		s = strings.ToValidUTF8(s[:limit], "") + " (cut)"
	}
	return s
}

// assignedWorkloadsHandler answers the poll of a Mac (#705) with the builds it is
// to begin, and with what its owner has switched off since:
//
//	"switch_off": {"order": 3, "platforms": ["ios"]}
//
// That goes on until the Mac says off_done=3. From the first time on it gets nothing new.
func assignedWorkloadsHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		m := macFromQuery(chi.URLParam(r, "providerID"), r.URL.Query())
		m.Address = sharedserver.Caller(sharedserver.ClientIP(r.Header, r.RemoteAddr))
		until, stop := sharedserver.UntilStop(r.Context())
		defer stop()
		until, cancel := context.WithTimeout(until, deps.PollWait)
		defer cancel()
		active, handovers, off, err := deps.Dispatcher.Ask(r.Context(), until, m)
		if err != nil {
			fault.Text(w, r, http.StatusInternalServerError, fmt.Errorf("poll of %s: %w", m.ProviderID, err))
			return
		}
		out := make([]map[string]any, 0, len(handovers))
		for _, h := range handovers {
			if a := assignment(m, h); a != nil {
				out = append(out, a)
			}
		}
		body := map[string]any{"provider_id": m.ProviderID, "count": len(out), "assignments": out}
		if m.Protocol >= 2 {
			body["active"] = append([]string{}, active...)
		}
		if off.Order > 0 {
			body["switch_off"] = map[string]any{"order": off.Order, "platforms": off.Platforms}
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store") // it may hold secrets
		_ = json.NewEncoder(w).Encode(body)
	}
}

// assignment is an attempt as the program of the Mac reads it.
func assignment(m store.Mac, h dispatcher.Handover) map[string]any {
	a := map[string]any{
		"attempt_id":  h.Attempt.ID,
		"workload_id": h.Build.ID,
		"deadline":    h.Attempt.Deadline,
	}
	if h.Job != nil {
		a["protocol"] = 2
		for k, v := range h.Job {
			a[k] = v
		}
	}
	switch b, program, ios := h.Build.AndroidBuild, h.Build.Program, h.Build.IOSBuild; {
	case b != nil:
		a["repo_url"], a["git_ref"], a["build_command"] = b.RepoURL, b.GitRef, b.BuildCommand
		a["image"], a["cpu"], a["memory_mib"] = b.Image, b.CPU, b.MemoryMiB
		// These mean the machine of the iPhone, whoever put them into the job.
		delete(a, "tart_image")
		delete(a, "xcode_version")
	case program != nil:
		// Its arguments and settings are in the job; these are what the queue has decided by.
		for k, v := range map[string]any{
			"run_id": h.Build.Labels["build_id"], "program_id": program.ProgramID, "copy": program.Copy,
			"image": program.Image, "image_mib": program.ImageMiB, "processor": cmp.Or(program.Processor, m.Program.Processor),
			"cpus": program.CPUs, "memory_mib": program.MemoryMiB, "card_memory_mib": program.CardMemoryMiB,
			"ends_after_secs": program.EndsAfterSecs, "port": program.Port, "ready": program.Ready, "internet": program.Internet,
		} {
			a[k] = v
		}
	case ios != nil:
		image := cmp.Or(h.Attempt.Image, ios.TartImage)
		for k, v := range map[string]any{
			"repo_url":            ios.RepoURL,
			"git_ref":             ios.GitRef,
			"build_command":       ios.BuildCommand,
			"tart_image":          image,
			"image":               image,
			"upload_url":          ios.UploadURL,
			"artifact_guest_path": ios.ArtifactGuestPath,
			"artifact_bucket":     ios.ArtifactBucket,
			"artifact_prefix":     ios.ArtifactPrefix,
			"cpu":                 ios.CPU,
		} {
			if _, inJob := h.Job[k]; !inJob {
				a[k] = v
			}
		}
	default:
		return nil
	}
	// Not from the job: what the Mac runs is what this service has placed.
	a["platform"] = h.Build.Platform()
	if m.Protocol >= 2 {
		a["native_allowed"] = h.NativeAllowed
	}
	return a
}

// What the Mac may ask again in a moment, whatever the other service has said: 503.
const (
	errNotPassedOn  = fault.Away("the build-gateway did not take it")
	errTrustUnknown = fault.Away("nobody says whether the Mac is trusted")
)

// ownAttempt returns the attempt in the path with its build. If it is not the
// Mac's, or not live unless ended is allowed, it answers the request itself and
// returns nil.
func ownAttempt(deps Deps, w http.ResponseWriter, r *http.Request, ended bool) (*store.Assignment, *store.Workload) {
	a, err := deps.Store.GetAssignment(r.Context(), chi.URLParam(r, "attemptID"))
	var wl *store.Workload
	if err == nil {
		wl, err = deps.Store.GetWorkload(r.Context(), a.WorkloadID)
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		http.Error(w, "assignment not found", http.StatusNotFound)
	case err != nil:
		fault.Text(w, r, http.StatusInternalServerError, err)
	case a.ProviderID != chi.URLParam(r, "providerID"):
		http.Error(w, "assignment belongs to another provider", http.StatusForbidden)
	case !ended && (a.LatestStatus.Terminal() || wl.Status.Terminal()):
		http.Error(w, "the build has already ended", http.StatusConflict)
	default:
		return a, wl
	}
	return nil, nil
}

// assignedWorkloadStatusHandler records what the Mac reports about a build, and
// passes it on to the build-gateway.
func assignedWorkloadStatusHandler(deps Deps) http.HandlerFunc {
	type statusReq struct {
		Status   string `json:"status"`
		ExitCode int32  `json:"exit_code"`
		Note     string `json:"note"`
		// Retry comes with "failed": the Mac did not do its part, another one can.
		Retry bool `json:"retry"`
		// Failure and Measured, see store.Result. A program from before them leaves them out.
		Failure  string          `json:"failure"`
		Measured json.RawMessage `json:"measured"`
		// Stage comes with "running" for a customer's program: fetching, starting, ready.
		Stage string `json:"stage"`
		// EndedSecsAgo comes with the end of a customer's program, which may be heard late.
		EndedSecsAgo int64 `json:"ended_secs_ago"`
	}
	return func(w http.ResponseWriter, r *http.Request) {
		var in statusReq
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			bodyError(w, r, err)
			return
		}
		st := store.Status(in.Status)
		if st != store.StatusRunning && !st.Terminal() {
			http.Error(w, "unknown status", http.StatusBadRequest)
			return
		}
		a, wl := ownAttempt(deps, w, r, true)
		if a == nil {
			return
		}
		// #843: the report counts only once it is stored. A daemon retries a
		// final report on a 5xx, so an error must not look like success; 409
		// tells it that the build already ended differently.
		//
		// Only the build-gateway knows the secrets, so only that can hide one in the
		// words of the Mac. Here nobody deletes them after 30 days either.
		in.Note = shortened(in.Note, 4<<10)
		note := in.Note
		if wl.HasSecrets() {
			note = ""
		}
		if wl.Type == store.TypeProgram {
			programStatus(deps, w, r, a, dispatcher.ProgramReport{
				Status: st, Stage: in.Stage, ExitCode: in.ExitCode, Failure: in.Failure, Note: note, Retry: in.Retry,
				Ago: time.Duration(min(max(in.EndedSecsAgo, 0), longAgo)) * time.Second,
			})
			return
		}
		var back bool
		var err error
		if in.Retry && st == store.StatusFailed {
			back, err = deps.Dispatcher.GiveBack(r.Context(), a.WorkloadID, a.ID, cmp.Or(note, "the "+wl.Host()+" gave the build back"))
		}
		if err == nil && !back {
			// A Mac that wants to give the build back, although it came back before: the
			// customer does not pay for what was no end of the build.
			gaveUp := in.Retry && st == store.StatusFailed
			result := &store.Result{ExitCode: in.ExitCode, Abandoned: gaveUp, Failure: shortened(in.Failure, 32)}
			if len(in.Measured) <= maxMeasured {
				result.Measured = string(in.Measured)
			}
			err = deps.Dispatcher.Report(r.Context(), a.WorkloadID, a.ID, st, note, result)
		}
		if errors.Is(err, store.ErrInvalidState) {
			http.Error(w, "the build has already ended", http.StatusConflict)
			return
		}
		if err != nil {
			fault.Text(w, r, http.StatusInternalServerError, fmt.Errorf("status of attempt %s not stored: %w", a.ID, err))
			return
		}
		// Best effort: the build-gateway reads back what it misses (#843), also that
		// a build is in the queue again. The routing key is the workload's
		// "build_id" label, stamped by the gateway on submit.
		if buildID := wl.Labels["build_id"]; buildID != "" && deps.BuildGateway != nil && !back {
			if err := deps.BuildGateway.ForwardStatus(r.Context(), buildID, a.ProviderID, string(st), in.Note, in.ExitCode); err != nil {
				deps.logger().Warn("poll status forward to build-gateway failed",
					slog.String("build_id", buildID),
					slog.String("attempt_id", a.ID),
					slog.String("status", string(st)),
					slog.String("error", err.Error()))
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"attempt_id": a.ID, "status": string(st), "drained": true})
	}
}

// assignedWorkloadLogsHandler relays the output of a running build to the
// build-gateway (#763): {stream,text?,lines?}. A Mac sends a batch again if it gets
// a 5xx; one from before protocol 2 goes on without it.
func assignedWorkloadLogsHandler(deps Deps) http.HandlerFunc {
	type logReq struct {
		Stream string   `json:"stream"`
		Text   string   `json:"text"`
		Lines  []string `json:"lines"`
		// From is where Text begins in all that a customer's program has written. With it a part that
		// comes twice is kept once.
		From *uint64 `json:"from"`
	}
	return func(w http.ResponseWriter, r *http.Request) {
		var in logReq
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			bodyError(w, r, err)
			return
		}
		// Coalesce text + lines into one ordered batch.
		lines := make([]string, 0, len(in.Lines)+1)
		if in.Text != "" {
			lines = append(lines, in.Text)
		}
		lines = append(lines, in.Lines...)
		a, wl := ownAttempt(deps, w, r, true)
		if a == nil {
			return
		}
		if wl.Type == store.TypeProgram {
			programLogs(deps, w, r, a, wl, in.From, strings.Join(lines, "\n"))
			return
		}
		if a.LatestStatus.Terminal() || wl.Status.Terminal() {
			http.Error(w, "the build has already ended", http.StatusConflict)
			return
		}
		forwarded := 0
		if buildID := wl.Labels["build_id"]; buildID != "" && len(lines) > 0 && deps.BuildGateway != nil {
			err := deps.BuildGateway.ForwardLogs(r.Context(), buildID, in.Stream, lines)
			if errors.Is(err, handlers.ErrBuildOver) {
				http.Error(w, "the build has already ended", http.StatusConflict)
				return
			}
			if err != nil {
				fault.Text(w, r, http.StatusInternalServerError, fmt.Errorf("%w: log of build %s, attempt %s: %w", errNotPassedOn, buildID, a.ID, err))
				return
			}
			forwarded = len(lines)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]any{"attempt_id": a.ID, "forwarded": forwarded})
	}
}

// assignedWorkloadSourceHandler gives the Mac the source that the customer sent.
// Whether it is still trusted is checked once more.
func assignedWorkloadSourceHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a, wl := ownAttempt(deps, w, r, false)
		if a == nil {
			return
		}
		switch err := deps.Dispatcher.CheckTrust(r.Context(), wl, a.ProviderID); {
		case errors.Is(err, store.ErrInvalidState):
			http.Error(w, "this "+wl.Host()+" is not trusted", http.StatusForbidden)
		case err != nil:
			w.Header().Set("Retry-After", "10")
			fault.Text(w, r, http.StatusInternalServerError, fmt.Errorf("%w: %s: %w", errTrustUnknown, a.ProviderID, err))
		default:
			deps.serveFile(w, r, a, wl, "source")
		}
	}
}

// assignedWorkloadArtifactHandler takes one file of a build from the Mac: a result, or, with
// the folder artifacts-on-failure, one of a build that has failed.
func assignedWorkloadArtifactHandler(deps Deps, folder string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a, wl := ownAttempt(deps, w, r, false); a != nil {
			deps.serveFile(w, r, a, wl, folder+"/"+url.PathEscape(chi.URLParam(r, "name")))
		}
	}
}

// assignedWorkloadStatementHandler takes what the Mac has signed about these results.
func assignedWorkloadStatementHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a, wl := ownAttempt(deps, w, r, false); a != nil {
			deps.serveFile(w, r, a, wl, "statement")
		}
	}
}

func (d Deps) serveFile(w http.ResponseWriter, r *http.Request, a *store.Assignment, wl *store.Workload, file string) {
	buildID := wl.Labels["build_id"]
	if buildID == "" || d.BuildGateway == nil {
		http.Error(w, "the build has no files", http.StatusNotFound)
		return
	}
	from := handlers.Attempt{BuildID: buildID, ProviderID: a.ProviderID, ID: a.ID, Round: wl.Round()}
	d.BuildGateway.ServeFile(w, r, from, file)
}

func (d Deps) logger() *slog.Logger {
	if d.Log == nil {
		return slog.Default()
	}
	return d.Log
}
