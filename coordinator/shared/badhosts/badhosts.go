// Package badhosts is the list of hosts that nobody reaches through the home of somebody else (ADR 0033): those that
// somebody has reported for fraud, and those that the operator has closed. antiabuse-svc answers it to vpn-svc, and vpn-svc
// to the computers of our owners, in the same words.
package badhosts

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"slices"
)

// List is that answer.
type List struct {
	// Hash names what is in the list, whatever its age.
	Hash string `json:"hash"`
	// AgeSecs is how long ago its sources have said so. A computer lets in no guest on a list that is too old.
	AgeSecs int64 `json:"age_secs"`
	// Hosts are closed alone, Domains with everything below them.
	Hosts   []string `json:"hosts,omitempty"`
	Domains []string `json:"domains,omitempty"`
}

// New is the list of them. It changes what it is given: in order, and each one once.
func New(hosts, domains []string) List {
	sum := sha256.New()
	for _, names := range []*[]string{&hosts, &domains} {
		slices.Sort(*names)
		*names = slices.Compact(*names)
		for _, name := range *names {
			_, _ = io.WriteString(sum, name+"\n")
		}
		_, _ = io.WriteString(sum, "\n")
	}
	return List{Hash: hex.EncodeToString(sum.Sum(nil)), Hosts: hosts, Domains: domains}
}

// Write answers l. Who has the same one already, and says so with ?have=<hash>, hears only how old it is now.
func (l List) Write(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("have") == l.Hash {
		l.Hosts, l.Domains = nil, nil
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(l)
}
