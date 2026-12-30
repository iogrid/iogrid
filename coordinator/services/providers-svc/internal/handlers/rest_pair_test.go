package handlers

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	providersv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1"
)

// newDaemonCSRPEM mints an ECDSA-P256 keypair, builds a PKCS#10 CSR
// with subject CN=daemon-pair-pending (matching what the Rust daemon's
// rcgen path now produces), and returns both the CSR PEM and the
// private key the test can use to round-trip-verify the signed cert.
func newDaemonCSRPEM(t *testing.T) (csrPEM string, priv *ecdsa.PrivateKey) {
	t.Helper()
	var err error
	priv, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("genkey: %v", err)
	}
	tmpl := &x509.CertificateRequest{}
	tmpl.Subject.CommonName = "daemon-pair-pending"
	der, err := x509.CreateCertificateRequest(rand.Reader, tmpl, priv)
	if err != nil {
		t.Fatalf("create csr: %v", err)
	}
	csrPEM = string(pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE REQUEST",
		Bytes: der,
	}))
	return
}

// TestPairDaemonREST_HappyPath exercises the JSON shim end-to-end:
// issue a token via the store, POST the daemon's PairingRequest shape
// with a real CSR, expect the daemon's PairingResponse shape back AND
// the issued cert's public key MUST equal the CSR's public key.
func TestPairDaemonREST_HappyPath(t *testing.T) {
	h := newTestHandler(t)
	tok, _ := h.Store.IssuePairingToken(context.Background(), "owner-rest", "", 0)
	csrPEM, priv := newDaemonCSRPEM(t)

	body, _ := json.Marshal(map[string]string{
		"pairing_token": tok,
		"csr_pem":       csrPEM,
		"display_name":  "Laptop",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/providers/pair", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()

	h.PairDaemonREST(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status: want 200, got %d body=%s", rr.Code, rr.Body.String())
	}
	var resp pairingRESTResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v body=%s", err, rr.Body.String())
	}
	if resp.ProviderID == "" {
		t.Fatalf("expected provider_id, got empty")
	}
	if !strings.Contains(resp.CertPEM, "BEGIN CERTIFICATE") {
		t.Fatalf("expected cert PEM, got %q", resp.CertPEM)
	}
	if !strings.Contains(resp.ServerCAPem, "BEGIN CERTIFICATE") {
		t.Fatalf("expected CA PEM, got %q", resp.ServerCAPem)
	}

	// CRITICAL #235 invariant: the issued certificate's public key
	// MUST be exactly the public key the daemon supplied in the CSR.
	// The server is forbidden from generating its own keypair.
	leafBlock, _ := pem.Decode([]byte(resp.CertPEM))
	if leafBlock == nil {
		t.Fatalf("leaf PEM did not decode")
	}
	leaf, err := x509.ParseCertificate(leafBlock.Bytes)
	if err != nil {
		t.Fatalf("parse leaf: %v", err)
	}
	leafPub, ok := leaf.PublicKey.(*ecdsa.PublicKey)
	if !ok {
		t.Fatalf("leaf pubkey wrong type %T", leaf.PublicKey)
	}
	if leafPub.X.Cmp(priv.PublicKey.X) != 0 || leafPub.Y.Cmp(priv.PublicKey.Y) != 0 {
		t.Fatalf("issued cert's public key does not match CSR's public key")
	}
}

// TestPairDaemonREST_RejectsEmptyCSR — the legacy silent-fallback path
// is gone. Without csr_pem (or the back-compat daemon_public_key_b64)
// providers-svc must return 400 InvalidArgument, never a fabricated
// keypair that the daemon can't verify it owns.
func TestPairDaemonREST_RejectsEmptyCSR(t *testing.T) {
	h := newTestHandler(t)
	tok, _ := h.Store.IssuePairingToken(context.Background(), "owner-rest-empty", "", 0)
	body, _ := json.Marshal(map[string]string{
		"pairing_token": tok,
		"csr_pem":       "",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/providers/pair", bytes.NewReader(body))
	rr := httptest.NewRecorder()
	h.PairDaemonREST(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: want 400, got %d body=%s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "csr_pem required") {
		t.Fatalf("expected csr_pem-required error, got %s", rr.Body.String())
	}
}

// TestPairDaemonREST_RejectsMalformedCSR — bogus PEM, not a CSR.
func TestPairDaemonREST_RejectsMalformedCSR(t *testing.T) {
	h := newTestHandler(t)
	tok, _ := h.Store.IssuePairingToken(context.Background(), "owner-rest-bad", "", 0)
	body, _ := json.Marshal(map[string]string{
		"pairing_token": tok,
		"csr_pem":       "-----BEGIN CERTIFICATE REQUEST-----\nnotbase64\n-----END CERTIFICATE REQUEST-----\n",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/providers/pair", bytes.NewReader(body))
	rr := httptest.NewRecorder()
	h.PairDaemonREST(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: want 400, got %d body=%s", rr.Code, rr.Body.String())
	}
}

func TestPairDaemonREST_BadJSON(t *testing.T) {
	h := newTestHandler(t)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/providers/pair", strings.NewReader("not json"))
	rr := httptest.NewRecorder()
	h.PairDaemonREST(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: want 400, got %d", rr.Code)
	}
}

func TestPairDaemonREST_BadToken(t *testing.T) {
	h := newTestHandler(t)
	csrPEM, _ := newDaemonCSRPEM(t)
	body, _ := json.Marshal(map[string]string{
		"pairing_token": "no-such",
		"csr_pem":       csrPEM,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/providers/pair", bytes.NewReader(body))
	rr := httptest.NewRecorder()
	h.PairDaemonREST(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("status: want 403, got %d body=%s", rr.Code, rr.Body.String())
	}
}

func TestPairDaemonREST_MissingToken(t *testing.T) {
	h := newTestHandler(t)
	body, _ := json.Marshal(map[string]string{})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/providers/pair", bytes.NewReader(body))
	rr := httptest.NewRecorder()
	h.PairDaemonREST(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: want 400, got %d", rr.Code)
	}
}

func TestPairDaemonREST_WrongMethod(t *testing.T) {
	h := newTestHandler(t)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/providers/pair", nil)
	rr := httptest.NewRecorder()
	h.PairDaemonREST(rr, req)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status: want 405, got %d", rr.Code)
	}
}

// postPair sends what `iogridd pair` sends and returns the status, the id of
// the machine and the reason of a refusal.
func postPair(t *testing.T, h *RegistrationHandler, body map[string]any) (status int, id, reason string) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	rr := httptest.NewRecorder()
	h.PairDaemonREST(rr, httptest.NewRequest(http.MethodPost, "/api/v1/providers/pair", bytes.NewReader(raw)))
	var out struct {
		ProviderID string `json:"provider_id"`
		Error      string `json:"error"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("status %d, body %q: %v", rr.Code, rr.Body, err)
	}
	return rr.Code, out.ProviderID, out.Error
}

// The answer to the first call got lost: the same code with the same key.
func TestPairDaemonREST_TheSameMachineMayAskAgain(t *testing.T) {
	h := newTestHandler(t)
	csr, _ := newDaemonCSRPEM(t)
	token, _ := issueFor(t, h, "owner-1")
	body := map[string]any{"pairing_token": token, "csr_pem": csr}
	_, first, _ := postPair(t, h, body)
	if status, again, reason := postPair(t, h, body); status != http.StatusOK || again != first {
		t.Errorf("second call: %d %q %q, want the machine %q", status, again, reason, first)
	}
	other, _ := newDaemonCSRPEM(t)
	body["csr_pem"] = other
	if status, _, reason := postPair(t, h, body); status != http.StatusForbidden || !strings.Contains(reason, "was used by another machine") {
		t.Errorf("another machine: %d %q", status, reason)
	}
}

// A machine changes its account only when the person says so, and the refusal
// uses nothing up and names no account.
func TestPairDaemonREST_AnotherAccountNeedsAWord(t *testing.T) {
	h := newTestHandler(t)
	csr, _ := newDaemonCSRPEM(t)
	token, _ := issueFor(t, h, "owner-1")
	_, id, _ := postPair(t, h, map[string]any{"pairing_token": token, "csr_pem": csr})

	token, pairing := issueFor(t, h, "owner-2")
	body := map[string]any{"pairing_token": token, "csr_pem": csr, "provider_id": id}
	for _, check := range []bool{true, false} {
		body["check"] = check
		status, _, reason := postPair(t, h, body)
		if status != http.StatusConflict || !strings.Contains(reason, "another iogrid account") || strings.Contains(reason, "owner-") {
			t.Errorf("check=%v: %d %q", check, status, reason)
		}
	}
	if got, err := getPairing(h, "owner-2", pairing); err != nil || got.GetProvider() != nil {
		t.Errorf("the code was used up: %v, %v", got, err)
	}

	body["change_account"] = true
	body["check"] = true
	if status, got, reason := postPair(t, h, body); status != http.StatusOK || got != "" {
		t.Errorf("check with the word: %d %q %q", status, got, reason)
	}
	body["check"] = false
	status, moved, reason := postPair(t, h, body)
	if status != http.StatusOK || moved == "" || moved == id {
		t.Errorf("with the word: %d %q %q", status, moved, reason)
	}
}

// In its own account a machine may use every code, and an id that does not
// belong to its key says nothing about it.
func TestPairDaemonREST_CheckWithinTheAccount(t *testing.T) {
	h := newTestHandler(t)
	csr, _ := newDaemonCSRPEM(t)
	token, _ := issueFor(t, h, "owner-1")
	_, id, _ := postPair(t, h, map[string]any{"pairing_token": token, "csr_pem": csr})
	other, _ := newDaemonCSRPEM(t)
	token, _ = issueFor(t, h, "owner-2")
	_, foreign, _ := postPair(t, h, map[string]any{"pairing_token": token, "csr_pem": other})

	token, _ = issueFor(t, h, "owner-1")
	for _, known := range []string{id, foreign, "", "not-an-id"} {
		body := map[string]any{"pairing_token": token, "csr_pem": csr, "provider_id": known, "check": true}
		if status, _, reason := postPair(t, h, body); status != http.StatusOK {
			t.Errorf("id %q: %d %q", known, status, reason)
		}
	}
	if status, again, reason := postPair(t, h, map[string]any{"pairing_token": token, "csr_pem": csr, "provider_id": id}); again != id {
		t.Errorf("paired again: %d %q %q, want %q", status, again, reason, id)
	}
	if status, _, _ := postPair(t, h, map[string]any{"pairing_token": "no-such", "csr_pem": csr, "check": true}); status != http.StatusForbidden {
		t.Errorf("check of a wrong code: %d, want 403", status)
	}
}

// The person at a suspended machine is told so, not sent for a new code.
func TestPairDaemonREST_SaysThatTheMachineIsSuspended(t *testing.T) {
	h := newTestHandler(t)
	csr, _ := newDaemonCSRPEM(t)
	token, _ := issueFor(t, h, "owner-1")
	_, id, _ := postPair(t, h, map[string]any{"pairing_token": token, "csr_pem": csr})
	if err := h.Store.DeactivateProvider(context.Background(), id, "test"); err != nil {
		t.Fatal(err)
	}
	token, _ = issueFor(t, h, "owner-1")
	elsewhere, _ := issueFor(t, h, "owner-2")
	for _, body := range []map[string]any{
		{"pairing_token": token},
		{"pairing_token": token, "provider_id": id, "check": true},
		{"pairing_token": elsewhere, "provider_id": id, "change_account": true},
	} {
		body["csr_pem"] = csr
		status, _, reason := postPair(t, h, body)
		if status != http.StatusPreconditionFailed || !strings.Contains(reason, "suspended or deactivated by iogrid") {
			t.Errorf("%v: %d %q", body["check"], status, reason)
		}
	}
}

// It is a new key, so only the mark says that this computer is a stopped one. The installer has to hear it when it asks,
// and not after it has replaced the program.
func TestPairDaemonREST_AStoppedComputerWithANewKey(t *testing.T) {
	h, mark := newTestHandler(t), strings.Repeat("c4", 32)
	csr, _ := newDaemonCSRPEM(t)
	token, _ := issueFor(t, h, "owner-1")
	_, id, _ := postPair(t, h, map[string]any{"pairing_token": token, "csr_pem": csr, "computer_mark": mark})
	csr, _ = newDaemonCSRPEM(t)
	token, _ = issueFor(t, h, "owner-1")
	body := map[string]any{"pairing_token": token, "csr_pem": csr, "computer_mark": mark, "check": true}
	if status, _, reason := postPair(t, h, body); status != http.StatusOK {
		t.Errorf("one that is in order: %d %q", status, reason)
	}
	if err := h.Store.DeactivateProvider(context.Background(), id, "test"); err != nil {
		t.Fatal(err)
	}
	for _, check := range []bool{true, false} {
		body["check"] = check
		if status, _, reason := postPair(t, h, body); status != http.StatusPreconditionFailed || !strings.Contains(reason, "suspended or deactivated by iogrid") {
			t.Errorf("check=%v: %d %q", check, status, reason)
		}
	}
}

// The mark of the hardware comes with a pairing, and nothing that this service says or writes has it (#1075).
func TestPairDaemonREST_SameComputer(t *testing.T) {
	var log bytes.Buffer
	h := newTestHandler(t)
	h.Log = slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctx, mark := context.Background(), strings.Repeat("c4", 32)
	const owner = "3d6f0f0e-6d2b-4a49-8f0e-0d2f6a1f9a11"
	pair := func(owner, mark string, want int) (id, answer string) {
		t.Helper()
		tok, err := h.Store.IssuePairingToken(ctx, owner, "", 0)
		if err != nil {
			t.Fatal(err)
		}
		csr, _ := newDaemonCSRPEM(t) // a new key each time
		raw, _ := json.Marshal(map[string]any{"pairing_token": tok, "csr_pem": csr, "display_name": "studio", "computer_mark": mark})
		rr := httptest.NewRecorder()
		h.PairDaemonREST(rr, httptest.NewRequest(http.MethodPost, "/api/v1/providers/pair", bytes.NewReader(raw)))
		var out pairingRESTResponse
		if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil || rr.Code != want {
			t.Fatalf("%d %s, want %d", rr.Code, rr.Body, want)
		}
		return out.ProviderID, rr.Body.String()
	}
	first, answer := pair(owner, mark, http.StatusOK)
	again, second := pair(owner, mark, http.StatusOK)
	if first != again {
		t.Error("set up again it is another entry")
	}
	if other, _ := pair("7a0f2c52-6d0c-4a5c-9a53-0c8f3f0b8d22", mark, http.StatusOK); other == first {
		t.Error("another owner has the entry")
	}
	// What is no mark is none, and stands in nobody's way. Two of them are not one computer.
	for _, bad := range []string{"", "1234", strings.Repeat("C4", 32), mark + mark, "' OR 1=1 --"} {
		a, _ := pair(owner, bad, http.StatusOK)
		if b, _ := pair(owner, bad, http.StatusOK); a == b || a == first {
			t.Errorf("%q counts as a mark", bad)
		}
	}
	shown := answer + second + log.String()
	list, err := h.ListProviders(ctx, connect.NewRequest(&providersv1.ListProvidersRequest{OwnerUserId: &commonv1.UUID{Value: owner}}))
	if err != nil {
		t.Fatal(err)
	}
	all, err := protojson.Marshal(list.Msg)
	if err != nil {
		t.Fatal(err)
	}
	shown += string(all)
	if !strings.Contains(shown, first) || strings.Contains(shown, mark[:16]) || strings.Contains(shown, "mark") {
		t.Errorf("the mark is told: %s", shown)
	}
}
