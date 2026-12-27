package programs

import (
	"encoding/json"
	"net/http"
)

// Refuse answers in the form of all errors of this service: a code for programs, a sentence for people, and
// the field of the order if it is about one.
func Refuse(w http.ResponseWriter, status int, code, message, field string) {
	body := map[string]string{"error": code, "message": message}
	if field != "" {
		body["field"] = field
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// Off answers where programs are not switched on.
func Off(w http.ResponseWriter) {
	Refuse(w, http.StatusServiceUnavailable, "programs_off", "ioGrid does not take programs yet.", "")
}
