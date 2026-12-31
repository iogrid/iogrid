package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
)

// refusal is an answer of another service that is meant for the person.
type refusal struct {
	status int
	body   []byte
}

func (e refusal) Error() string { return fmt.Sprintf("%d %s", e.status, e.body) }

// code is the word that the refusal has for programs, or nothing.
func (e refusal) code() string {
	var in struct{ Code string }
	_ = json.Unmarshal(e.body, &in)
	return in.Code
}

// refused says whether err is a refusal with this code.
func refused(err error, code string) bool {
	var said refusal
	return errors.As(err, &said) && said.code() == code
}

// errNoDoor says that this version of a service does not know what it was asked for.
var errNoDoor = errors.New("another version of it")

// tell calls an internal door, and reads the answer into out. The time of the context is all that
// bounds it: some doors need longer than the calls that a page waits for.
func tell(ctx context.Context, service string, to clients.IdentityRawForwarder, method, path string, in, out any) error {
	return tellMost(ctx, 1<<20, service, to, method, path, in, out)
}

// tellMost is tell for an answer of up to so many bytes. A longer one is an error, and not the beginning of it.
func tellMost(ctx context.Context, most int64, service string, to clients.IdentityRawForwarder, method, path string, in, out any) error {
	if to.BaseURL == "" || to.ServiceToken == "" || to.HTTPClient == nil {
		return fault.Away(service + " is not configured")
	}
	var body io.Reader = http.NoBody
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(to.BaseURL, "/")+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+to.ServiceToken)
	req.Header.Set("Content-Type", "application/json")
	client := *to.HTTPClient
	client.Timeout = 0
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", service, err)
	}
	defer func() { _ = resp.Body.Close() }()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, most+1))
	if err != nil {
		return fmt.Errorf("%s: %w", service, err)
	}
	if int64(len(answer)) > most {
		return fmt.Errorf("%s: the answer to %s %s is longer than %d bytes", service, method, path, most)
	}
	said := refusal{resp.StatusCode, answer}
	switch {
	case resp.StatusCode/100 == 2:
		if out == nil || resp.StatusCode == http.StatusNoContent {
			return nil
		}
		return json.Unmarshal(answer, out)
	case resp.StatusCode/100 == 4 && resp.StatusCode != http.StatusUnauthorized && said.code() != "":
		return said
	case resp.StatusCode == http.StatusNotFound, resp.StatusCode == http.StatusMethodNotAllowed:
		// Not one of its own answers: this version of it has no such door yet.
		return fmt.Errorf("%w (%w)", fault.Away(fmt.Sprintf("%s has no %s %s", service, method, path)), errNoDoor)
	case resp.StatusCode == http.StatusBadGateway, resp.StatusCode == http.StatusServiceUnavailable, resp.StatusCode == http.StatusGatewayTimeout:
		return fault.Away(fmt.Sprintf("%s: %s %.200s", service, resp.Status, answer))
	}
	return fmt.Errorf("%s: %s %.200s", service, resp.Status, answer)
}

// writeTold passes a refusal on as it is; everything else is a fault of ours.
func writeTold(w http.ResponseWriter, r *http.Request, err error) {
	var said refusal
	if !errors.As(err, &said) {
		writeFault(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(said.status)
	_, _ = w.Write(said.body)
}
