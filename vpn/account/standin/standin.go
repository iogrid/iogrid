// Package standin is our server as the sign-in and the VPN of a computer see it (docs/contracts/account-app-v1.md), for tests
// alone. Each mail has the code 123456, and everybody has 2 GRID.
package standin

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Digits are in every mail.
const Digits = "123456"

// Server knows everybody who signs in. Its fields are for whoever holds Mu.
type Server struct {
	Mu sync.Mutex
	// Heard has every question, as "POST /v1/auth/code".
	Heard []string
	// Says is another answer to one of them, until it is taken out. 0 breaks the connection after the work is done.
	Says map[string]int
	// Available is the balance of everybody, in thousand-millionths of a GRID.
	Available string
	// Gift is "given" or "waiting".
	Gift     string
	IsFrozen bool
	// Life is how long a sign-in works before it has to be renewed.
	Life time.Duration
	// Devices are the keys that are good, by the number of the device.
	Devices map[string]string
	// Names are what the devices are called.
	Names map[string]string
	// Real, when it is there, is the device that everybody gets and nobody ends: its key is good at our real server.
	Real  Device
	reals int // how many still have it

	mails  map[string]string // the address by the secret of the program that has asked
	opens  map[string]bool
	renews map[string]bool // once each
	n      int
}

// Device is one of an account, as the line with which the service hears of it ("do":"sign-in").
type Device struct {
	ID       string `json:"device"`
	Customer string `json:"customer"`
	Key      string `json:"key"`
}

// Customer is the account of everybody.
const Customer = "5d1f0000-0000-4000-8000-000000000001"

// New has nobody in it.
func New() *Server {
	return &Server{Says: map[string]int{}, Available: "2000000000", Gift: "given", Life: time.Hour, Devices: map[string]string{}, Names: map[string]string{},
		mails: map[string]string{}, opens: map[string]bool{}, renews: map[string]bool{}}
}

// Asked is how often this has come.
func (s *Server) Asked(what string) (n int) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	for _, one := range s.Heard {
		if strings.HasPrefix(one, what) {
			n++
		}
	}
	return n
}

// Left is how many keys have been made and not ended. Of the real one each counts. It needs Mu, as in Set.
func (s *Server) Left() int {
	if _, isThere := s.Devices[s.Real.ID]; isThere {
		return len(s.Devices) - 1 + s.reals
	}
	return len(s.Devices)
}

// Set changes something while it runs.
func (s *Server) Set(change func(*Server)) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	change(s)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	what := r.Method + " " + r.URL.Path
	s.Heard = append(s.Heard, what)
	status, isOther := s.Says[what]
	if isOther && status != 0 {
		give(w, status, nil)
		return
	}
	code, answer := s.answer(r, what)
	if isOther {
		panic(http.ErrAbortHandler)
	}
	give(w, code, answer)
}

func (s *Server) answer(r *http.Request, what string) (status int, answer any) {
	var asks struct{ Email, Browser, Code, Refresh_token, Name, API_key string } //nolint:revive // as it stands in the question
	_ = json.NewDecoder(r.Body).Decode(&asks)
	switch what {
	case "POST /v1/auth/code":
		s.mails[asks.Browser] = asks.Email
		return http.StatusAccepted, nil
	case "POST /v1/auth/code/use":
		if asks.Code != Digits || s.mails[asks.Browser] != asks.Email {
			return http.StatusForbidden, nil
		}
		delete(s.mails, asks.Browser)
		return http.StatusOK, s.signIn()
	case "POST /v1/auth/refresh":
		if !s.renews[asks.Refresh_token] {
			return http.StatusUnauthorized, nil
		}
		delete(s.renews, asks.Refresh_token)
		return http.StatusOK, s.signIn()
	case "POST /v1/auth/sign-out":
		delete(s.renews, asks.Refresh_token)
		return http.StatusNoContent, nil
	// What the service asks with the key of the device. Nobody is there who would let anything through.
	case "GET /v1/vpn/regions":
		return http.StatusOK, map[string]any{"regions": []any{map[string]any{"region": "gb-london", "healthy_providers": 1}}}
	case "POST /v1/vpn/sessions/mobile":
		switch purse := map[string]string{"available": s.Available, "price_per_gb": "1000000000"}; {
		case !s.knows(asks.API_key):
			return http.StatusUnauthorized, nil
		case s.Available == "0":
			return http.StatusPaymentRequired, map[string]any{"code": "balance_empty", "balance": purse}
		default:
			return http.StatusServiceUnavailable, map[string]any{"code": "no_provider", "balance": purse}
		}
	case "GET /v1/vpn/customers/" + Customer + "/plan":
		if !s.knows(r.Header.Get("X-API-Key")) {
			return http.StatusUnauthorized, nil
		}
		return http.StatusOK, map[string]any{"used_bytes": 0, "free_bytes": 0, "balance": map[string]string{"available": s.Available, "price_per_gb": "1000000000"}}
	}
	if !s.opens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")] {
		return http.StatusUnauthorized, nil
	}
	const all = "/api/v1/vpn/devices"
	switch {
	case what == "GET /api/v1/vpn/balance":
		b := map[string]any{"available": s.Available, "price_per_gb": "1000000000", "gift": s.Gift}
		if s.IsFrozen {
			b["frozen"] = true
		}
		return http.StatusOK, b
	case what == "GET "+all:
		list := []map[string]string{}
		for id := range s.Devices {
			list = append(list, map[string]string{"id": id, "name": s.Names[id], "created_at": "2027-01-01T10:00:00Z"})
		}
		return http.StatusOK, map[string]any{"devices": list}
	case what == "POST "+all:
		s.n++
		d := Device{fmt.Sprintf("0b9c0000-0000-4000-8000-%012d", s.n), Customer, fmt.Sprintf("iog_stand_in_%020d", s.n)}
		if s.Real.Key != "" {
			d = s.Real
			if _, isThere := s.Devices[d.ID]; !isThere {
				s.reals = 0
			}
			s.reals++
		}
		s.Devices[d.ID], s.Names[d.ID] = d.Key, asks.Name
		return http.StatusCreated, map[string]string{"id": d.ID, "name": asks.Name, "created_at": "2027-01-01T10:00:00Z", "key": d.Key, "customer_id": d.Customer}
	case strings.HasPrefix(what, "DELETE "+all+"/"):
		id := strings.TrimPrefix(r.URL.Path, all+"/")
		if _, isThere := s.Devices[id]; !isThere {
			return http.StatusNotFound, nil
		}
		if id != s.Real.ID {
			delete(s.Devices, id)
		} else if s.reals > 0 {
			s.reals--
		}
		return http.StatusNoContent, nil
	}
	return http.StatusNotFound, nil
}

func (s *Server) knows(key string) bool {
	for _, one := range s.Devices {
		if one == key {
			return true
		}
	}
	return false
}

func (s *Server) signIn() any {
	s.n++
	open, renew := fmt.Sprintf("opens-%d", s.n), fmt.Sprintf("renews-%d", s.n)
	s.opens = map[string]bool{open: true}
	s.renews[renew] = true
	return map[string]any{"access_token": open, "access_token_expires_at": time.Now().Add(s.Life), "refresh_token": renew, "user": map[string]string{"id": "1"}}
}

func give(w http.ResponseWriter, status int, answer any) {
	if answer == nil && status >= http.StatusBadRequest {
		code := "stand_in"
		if status == http.StatusUnauthorized {
			code = "unauthenticated" // as our server: without it a 401 is not from there
		}
		answer = map[string]string{"code": code, "message": "The stand-in has said no."}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if answer != nil {
		_ = json.NewEncoder(w).Encode(answer)
	}
}
