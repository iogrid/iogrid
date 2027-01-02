package ai

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

// failure is an answer that says no, in the form of OpenAI's.
type failure struct {
	status        int
	code, message string
	again         time.Duration // when it is worth to come back; 0: that is not said
	longest       time.Duration // the sound was longer than this, which is what the computer takes; 0: that is not it
	through       bool          // only for a pass: the same call can still be made over our server
}

// The words that OpenAI's libraries know for a kind of error.
func (f *failure) kind() string {
	switch {
	case f.status == http.StatusUnauthorized:
		return "authentication_error"
	case f.status == http.StatusPaymentRequired:
		return "insufficient_quota"
	case f.status == http.StatusTooManyRequests:
		return "rate_limit_error"
	case f.status < 500:
		return "invalid_request_error"
	}
	return "server_error"
}

func (f *failure) body() []byte {
	type inner struct {
		Message string  `json:"message"`
		Type    string  `json:"type"`
		Param   *string `json:"param"`
		Code    string  `json:"code"`
	}
	b, _ := json.Marshal(struct {
		Error   inner `json:"error"`
		Through bool  `json:"through,omitempty"`
	}{inner{Message: f.message, Type: f.kind(), Code: f.code}, f.through})
	return b
}

func (f *failure) write(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Iogrid-Error", f.code) // as at the other doors, for whoever reads no JSON
	if f.longest > 0 {
		w.Header().Set(longestSound, strconv.Itoa(int(f.longest.Seconds())))
	}
	if f.again > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(f.again.Seconds())))
	}
	w.WriteHeader(f.status)
	_, _ = w.Write(f.body())
}

// refuse says no before the call has gone to a computer. Whoever is still sending a sound hears it too.
func (f *failure) refuse(w http.ResponseWriter, r *http.Request) {
	if f.status != http.StatusRequestTimeout {
		if b, ok := r.Body.(*body); ok { // what is only read away takes no memory (room.go)
			r.Body = b.ReadCloser
		}
		sharedserver.ReadOn(w, r, 2*maxSound)
	}
	f.write(w)
}

// longestSound is the header in which a computer says how long a sound may be that it takes, in seconds: as much
// as it can write down in time, by what it has measured itself. The customer reads it with our no.
const longestSound = "Iogrid-Longest-Sound-S"

// tooLong is no server's error: with one of those the libraries of OpenAI send the same sound again.
func tooLong(most time.Duration) *failure {
	return &failure{status: http.StatusRequestEntityTooLarge, code: "too_slow", longest: most,
		message: fmt.Sprintf("The computers with this model that are there now write down at most %.3g minutes of sound in one call. "+
			"Please send it in parts. This call is free.", most.Minutes())}
}

func bad(message string) *failure {
	return &failure{status: http.StatusBadRequest, code: "bad_request", message: message}
}

// What stands against a call that is right in itself.
var (
	noKey  = &failure{status: http.StatusUnauthorized, code: "invalid_api_key", message: "This needs an API key of ioGrid: Authorization: Bearer <key>."}
	nobody = &failure{status: http.StatusServiceUnavailable, code: "model_not_ready", again: 30 * time.Second,
		message: "No computer with this model is there at the moment. Please try again in 30 seconds."}
	// No setting names computers for this workspace, so to come again soon does not help.
	noComputers = &failure{status: http.StatusServiceUnavailable, code: "model_not_ready", again: time.Hour,
		message: "No computers are set up for AI in your workspace yet. Please write to ioGrid."}
	full = &failure{status: http.StatusServiceUnavailable, code: "model_busy", again: 5 * time.Second,
		message: "All computers with this model are at work. Please try again in 5 seconds."}
	broken = &failure{status: http.StatusBadGateway, code: "model_failed", again: 5 * time.Second,
		message: "The computer with this model went away or failed. This call is free. Please try again."}
	late = &failure{status: http.StatusGatewayTimeout, code: "too_slow",
		message: "The answer took too long and was stopped. This call is free."}
	noLedger = &failure{status: http.StatusServiceUnavailable, code: "try_again_later", again: 10 * time.Second,
		message: "The credit cannot be checked at the moment. Please try again in 10 seconds."}
)
