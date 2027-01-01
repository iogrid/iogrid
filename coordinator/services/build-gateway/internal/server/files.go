package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

// The routes that carry files (ADR 0003), and the log.

const (
	checksumHeader = "X-Iogrid-Sha256"
	// givenBackHeader: how many Macs had lost the build or given it back when the one
	// that sends the file got it.
	givenBackHeader = "X-Iogrid-Given-Back"
	// These name that Mac and its attempt.
	providerHeader = "X-Iogrid-Provider-Id"
	attemptHeader  = "X-Iogrid-Attempt-Id"
)

// idleLimit is how long the client may stand still. (The server has no time limit
// for a request, because a file may take long.)
var idleLimit = time.Minute // a test shortens it

func checksum(r *http.Request) string {
	return strings.ToLower(strings.TrimSpace(r.Header.Get(checksumHeader)))
}

// serveFile answers with f, or with the part of it that a Range header asks for.
func serveFile(w http.ResponseWriter, r *http.Request, f io.ReadSeeker, name, sum string) {
	// Never the type of the content: it comes from a build and is opened in a browser.
	serveAs(w, r, f, "application/octet-stream", name, sum)
}

func serveAs(w http.ResponseWriter, r *http.Request, f io.ReadSeeker, contentType, name, sum string) {
	h := w.Header()
	h.Set("Content-Type", contentType)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	h.Set(checksumHeader, sum)
	h.Set("ETag", `"`+sum+`"`) // for If-Range
	// Each range is a read of its own from the store, and a request can ask for thousands.
	// Whoever asks for more than one gets the whole file, as HTTP allows.
	if strings.Contains(r.Header.Get("Range"), ",") {
		r.Header.Del("Range")
	}
	http.ServeContent(w, r, "", time.Time{}, f)
}

// --- PUT /v1/builds/{id}/source ---------------------------------------------

func (h *handlers) putSource(w http.ResponseWriter, r *http.Request) {
	id, _ := auth.IdentityFrom(r.Context())
	b, err := h.deps.Service.PutSource(r.Context(), id.WorkspaceID, chi.URLParam(r, "id"), checksum(r), r.ContentLength, r.Body)
	if err != nil {
		h.serviceError(w, r, err)
		return
	}
	h.writeBuild(w, r, http.StatusAccepted, b)
}

// --- GET /v1/builds/{id}/artifacts/{name}, .../artifacts-on-failure/{name} ----

// getArtifact answers with a file from one of the two lists: open is OpenResult or
// OpenOnFailure.
func (h *handlers) getArtifact(open func(ctx context.Context, workspaceID, id, name string) (*builds.Artifact, io.ReadSeekCloser, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, _ := auth.IdentityFrom(r.Context())
		art, f, err := open(r.Context(), id.WorkspaceID, chi.URLParam(r, "id"), chi.URLParam(r, "name"))
		if err != nil {
			h.serviceError(w, r, err)
			return
		}
		defer f.Close()
		serveFile(w, r, f, art.Name, art.SHA256)
	}
}

// getShown answers with a film or a picture of a build, for the page of that build on our website: it is the one answer with
// a file of a customer that a browser shows there and does not save.
func (h *handlers) getShown(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	art, f, err := h.deps.Service.OpenShown(r.Context(), chi.URLParam(r, "workspace"), chi.URLParam(r, "id"), name)
	if err != nil {
		h.serviceError(w, r, err)
		return
	}
	defer f.Close()
	// A browser that plays a film asks for one part after the other. It may keep them, but asks each time whether it may
	// still show them.
	w.Header().Set("Cache-Control", "private, no-cache")
	serveAs(w, r, f, builds.ShownType(name), art.Name, art.SHA256)
}

// --- internal: what workloads-svc asks for on behalf of a Mac ----------------

func (h *handlers) internalJob(w http.ResponseWriter, r *http.Request) {
	job, err := h.deps.Service.Job(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		h.serviceError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, job)
}

func (h *handlers) internalSource(w http.ResponseWriter, r *http.Request) {
	b, f, err := h.deps.Service.OpenSource(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		h.serviceError(w, r, err)
		return
	}
	defer f.Close()
	serveFile(w, r, f, "source.tar.gz", b.SourceSHA256)
}

// origin says which Mac sends r. If the answer is false, it is written already.
func origin(w http.ResponseWriter, r *http.Request) (builds.Origin, bool) {
	round, err := strconv.Atoi(r.Header.Get(givenBackHeader))
	if err != nil && r.Header.Get(givenBackHeader) != "" {
		writeError(w, http.StatusBadRequest, "invalid_header", givenBackHeader+" must be a number")
		return builds.Origin{}, false
	}
	return builds.Origin{Round: round, ProviderID: r.Header.Get(providerHeader), AttemptID: r.Header.Get(attemptHeader)}, true
}

// internalPutArtifact stores a file by put, which is PutResult or PutOnFailure.
func (h *handlers) internalPutArtifact(put func(ctx context.Context, id, name, sum string, size int64, from builds.Origin, body io.Reader) (*builds.Artifact, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		from, ok := origin(w, r)
		if !ok {
			return
		}
		art, err := put(r.Context(), chi.URLParam(r, "id"), chi.URLParam(r, "name"), checksum(r), r.ContentLength, from, r.Body)
		if err != nil {
			h.serviceError(w, r, err)
			return
		}
		writeJSON(w, http.StatusCreated, art)
	}
}

func (h *handlers) internalPutStatement(w http.ResponseWriter, r *http.Request) {
	from, ok := origin(w, r)
	if !ok {
		return
	}
	var e builds.Envelope
	if err := decodeJSON(r, &e); err != nil {
		bodyError(w, r, err)
		return
	}
	if err := h.deps.Service.PutStatement(r.Context(), chi.URLParam(r, "id"), from, &e); err != nil {
		h.serviceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- GET /v1/builds/{id}/logs ------------------------------------------------

// getLogs streams the log, or answers with its last lines as text when ?format=text asks for that.
func (h *handlers) getLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	switch {
	case q.Get("format") == "text":
		h.logText(w, r)
	case q.Has("format"):
		h.serviceError(w, r, &builds.ErrValidation{Field: "format", Message: "is text, or left out for the stream"})
	case q.Has("tail"):
		h.serviceError(w, r, &builds.ErrValidation{Field: "tail", Message: "goes with format=text; the stream has the whole log"})
	default:
		h.streamLogs(w, r)
	}
}

const usualTail = 300

func (h *handlers) logText(w http.ResponseWriter, r *http.Request) {
	tail, err := wholeNumber(r, "tail", 1, builds.MaxLogTail, usualTail)
	if err != nil {
		h.serviceError(w, r, err)
		return
	}
	id, _ := auth.IdentityFrom(r.Context())
	// Tenancy check: 404 if the caller doesn't own the build.
	b, err := h.deps.Service.Ask(r.Context(), id.WorkspaceID, chi.URLParam(r, "id"))
	if err != nil {
		h.serviceError(w, r, err)
		return
	}
	done, err := h.deps.Service.Follow(id.WorkspaceID)
	if err != nil {
		h.serviceError(w, r, err)
		return
	}
	defer done()
	lines, err := h.deps.Service.LogTail(r.Context(), b.ID, tail)
	if err != nil {
		h.serviceError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	// The text comes from a build.
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	for _, line := range lines {
		if _, err := io.WriteString(w, line.Text+"\n"); err != nil {
			return
		}
	}
}

const (
	logPoll      = time.Second
	logKeepalive = 15 * time.Second
	// logTail is how long the last lines of a build may still come in after its end.
	logTail = 2 * time.Second
)

// keyAgain is how often a log that is followed asks whether its key is still good.
var keyAgain = 15 * time.Second

// streamLogs sends the log from its first line, or from the one after
// Last-Event-ID, and goes on until the build has ended. It reads the store, so that
// it does not matter which replica gets the lines, and an old log can be read too. It
// ends with its key: whoever asks again is refused then.
func (h *handlers) streamLogs(w http.ResponseWriter, r *http.Request) {
	ctx, stop := sharedserver.UntilStop(r.Context())
	defer stop()
	id, _ := auth.IdentityFrom(ctx)
	buildID := chi.URLParam(r, "id")
	// Tenancy check: 404 if the caller doesn't own the build.
	b, err := h.deps.Service.Ask(ctx, id.WorkspaceID, buildID)
	if err != nil {
		h.serviceError(w, r, err)
		return
	}
	done, err := h.deps.Service.Follow(id.WorkspaceID)
	if err != nil {
		h.serviceError(w, r, err)
		return
	}
	defer done()
	var after uint64
	if lid := r.Header.Get("Last-Event-ID"); lid != "" {
		after, _ = strconv.ParseUint(lid, 10, 63)
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	rc := http.NewResponseController(w)
	tick := time.NewTicker(logPoll)
	defer tick.Stop()
	quietSince, asked := time.Now(), time.Now()
	for {
		if time.Since(asked) > keyAgain {
			if auth.Ended(ctx) {
				return
			}
			asked = time.Now()
		}
		// b was read before the lines: if it has ended, they are complete but for
		// those that a Mac sent at the same time as its final status.
		lines, err := h.deps.Service.Logs(ctx, buildID, after)
		for _, line := range lines {
			if werr := writeSSE(w, line); werr != nil {
				return
			}
			after = line.Seq
		}
		switch {
		case err != nil: // the database is away for a moment: go on later
			h.deps.Logger.Warn("log not read", "build_id", buildID, "error", err.Error())
		case len(lines) > 0:
			quietSince = time.Now()
			if rc.Flush() != nil {
				return
			}
			continue // there may be another page
		case b.Status.Terminal() && (b.FinishedAt == nil || time.Since(*b.FinishedAt) > logTail):
			_, _ = fmt.Fprintf(w, "event: end\ndata: {\"status\":%q,\"exit_code\":%d}\n\n", b.Status, b.ExitCode)
			_ = rc.Flush()
			return
		}
		if time.Since(quietSince) > logKeepalive {
			// SSE comment line keeps intermediaries from closing the connection.
			if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil {
				return
			}
			quietSince = time.Now()
		}
		if rc.Flush() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		// No Ask: behind a proxy nobody notices for a quarter of an hour that the machine of
		// a customer is gone, so an open connection is no sign of them.
		if next, err := h.deps.Service.Get(ctx, id.WorkspaceID, buildID); err == nil {
			b = next
		}
	}
}
