package handlers

import "net/http"

// EarnOpen says which parts somebody can switch on today to earn with a computer. The application asks it, so the day on
// which a part opens needs no new version of the application (docs/contracts/earn-computer-v1.md).
//
//	GET /api/v1/earn/open   200 {"open":["programs"]}
func EarnOpen(parts []string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string][]string{"open": append([]string{}, parts...)})
	}
}
