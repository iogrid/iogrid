// rest_pair.go implements the legacy REST shim for daemon pairing.
//
// The Rust daemon's iogrid-transport identity module POSTs JSON to
// `/api/v1/providers/pair` (see daemon/crates/transport/src/identity.rs).
// The canonical Connect-RPC handler lives under the
// `/iogrid.providers.v1.ProviderRegistrationService/PairDaemon` path
// (mounted by routes.go).
//
// This shim translates the daemon's lean PairingRequest JSON shape
// into the richer providersv1.PairDaemonRequest proto, invokes the
// in-process Connect handler, and projects the response back into the
// daemon's PairingResponse JSON shape.
//
// Keeping the shim in-process (rather than as a separate caller against
// the Connect endpoint) avoids a self-loopback HTTP hop and keeps a
// single source of truth for pairing — the RegistrationHandler.
package handlers

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"

	"connectrpc.com/connect"

	providersv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
	"github.com/iogrid/iogrid/coordinator/shared/server"
)

// pairingRESTRequest mirrors the daemon's PairingRequest serde shape.
type pairingRESTRequest struct {
	PairingToken string `json:"pairing_token"`
	// CSRPem is the daemon-generated PKCS#10 PEM. As of #235 this
	// field is REQUIRED: the daemon now mints its own ECDSA-P256
	// keypair locally via rcgen and ships only the CSR over the wire.
	// providers-svc parses the CSR, verifies its self-signature, and
	// signs the embedded public key — it never generates a keypair on
	// behalf of the daemon (doing so would force the daemon to trust a
	// server-side private key it never sees, the original #235 bug).
	CSRPem string `json:"csr_pem"`
	// DisplayName is the operator-visible label for the paired daemon
	// in /admin/providers + /provide. Populated by the Rust daemon from
	// the OS hostname (gethostname(3) / GetComputerNameExW) via
	// `iogrid-transport::identity::local_display_name`. The key, not the
	// name, says which machine it is. Empty when the daemon cannot read
	// the hostname: the server then makes one (`provider-<short-id>`).
	DisplayName string `json:"display_name,omitempty"`
	// DaemonPublicKeyB64 is base64-std-encoded SPKI DER. RETAINED for
	// back-compat with older test harnesses + the Connect-RPC path —
	// when the JSON shim receives a CSR, the SPKI is extracted from it
	// and this field is ignored.
	DaemonPublicKeyB64 string `json:"daemon_public_key_b64,omitempty"`
	// ProviderID is the id that the machine has already. If it is in another
	// account than the token's, the answer is 409 and the token stays unused,
	// unless ChangeAccount says that the person wants the change.
	ProviderID    string `json:"provider_id,omitempty"`
	ChangeAccount bool   `json:"change_account,omitempty"`
	// ComputerMark says that this is the same hardware as in an earlier pairing: a hash that the program makes of a
	// number of the hardware (daemon/crates/transport/src/same_computer.rs). It is compared among the machines of the
	// token's owner alone. Whatever does not look like one is none. It stands in no answer and in no log.
	ComputerMark string `json:"computer_mark,omitempty"`
	// Check only asks if the pairing would be accepted: 200 and {}.
	Check bool `json:"check,omitempty"`
}

// pairingRESTResponse mirrors the daemon's PairingResponse serde shape.
type pairingRESTResponse struct {
	CertPEM     string `json:"cert_pem"`
	ProviderID  string `json:"provider_id"`
	ServerCAPem string `json:"server_ca_pem"`
	// OnlyKinds is what the machine may do from now on. Without it there is no limit. A program that
	// does not know the field leaves it out.
	OnlyKinds providerauth.Limit `json:"only_kinds,omitzero"`
}

// PairDaemonREST exposes the Connect PairDaemon RPC over a flat JSON
// REST endpoint at /api/v1/providers/pair. Returns 4xx on validation
// errors and 5xx on internal failures; the body is always a
// {"error":"..."} envelope on failure.
func (h *RegistrationHandler) PairDaemonREST(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var in pairingRESTRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeBodyError(w, r, err)
		return
	}
	if in.PairingToken == "" {
		writeJSONError(w, http.StatusBadRequest, "pairing_token required")
		return
	}

	// #235: the daemon now generates its own keypair locally and ships
	// the CSR. Extract the embedded public key + verify the CSR's
	// self-signature so the issued cert binds to a key the daemon
	// actually holds.
	//
	// The legacy daemon_public_key_b64 fallback path is preserved only
	// when csr_pem is absent so that older test fixtures (and the
	// Connect-RPC handler tests) keep working — production builds of
	// the daemon always send csr_pem.
	var pubKey []byte
	switch {
	case in.CSRPem != "":
		spki, err := publicKeyFromCSRPEM(in.CSRPem)
		if err != nil {
			writeFailure(w, r, http.StatusBadRequest, fmt.Errorf("csr_pem: %w", err))
			return
		}
		pubKey = spki
	case in.DaemonPublicKeyB64 != "":
		var err error
		pubKey, err = base64.StdEncoding.DecodeString(in.DaemonPublicKeyB64)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "daemon_public_key_b64 must be base64")
			return
		}
		if len(pubKey) == 0 {
			writeJSONError(w, http.StatusBadRequest, "daemon_public_key_b64 was empty")
			return
		}
	default:
		// Hard error: silently fabricating a keypair server-side is
		// exactly the #235 bug. Require the daemon to supply one path
		// or the other.
		writeJSONError(w, http.StatusBadRequest,
			"csr_pem required (daemon must generate its own keypair); "+
				"daemon_public_key_b64 accepted as legacy fallback")
		return
	}

	mark := store.ReadHardwareMark(in.ComputerMark)
	if in.Check || in.ProviderID != "" {
		if err := h.checkAccount(r.Context(), in.PairingToken, pubKey, in.ProviderID, mark, in.ChangeAccount); err != nil {
			writePairingError(w, r, err)
			return
		}
	}
	if in.Check {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}\n"))
		return
	}

	req := &providersv1.PairDaemonRequest{
		PairingToken:    in.PairingToken,
		DaemonPublicKey: pubKey,
		DisplayName:     in.DisplayName,
	}

	resp, err := h.pairDaemon(r.Context(), req, server.ClientIP(r.Header, r.RemoteAddr), mark)
	if err != nil {
		writePairingError(w, r, err)
		return
	}

	out := pairingRESTResponse{
		CertPEM:     string(resp.Msg.GetDaemonCertificate()),
		ProviderID:  resp.Msg.GetProvider().GetId().GetValue(),
		ServerCAPem: string(resp.Msg.GetServerCaBundle()),
		OnlyKinds:   limitOf(resp.Msg.GetProvider().GetOnlyKinds()),
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(out)
}

// publicKeyFromCSRPEM parses a PEM-encoded PKCS#10 CSR, verifies the
// embedded self-signature, and returns the DER-encoded SubjectPublicKey
// (SPKI) ready to hand to ca.IssueDaemonCert. Returns a descriptive
// error on any malformed input so the daemon-side log makes the cause
// obvious; the bytes are NEVER consumed unverified — a CSR whose
// signature does not match its public key is rejected.
func publicKeyFromCSRPEM(pemText string) ([]byte, error) {
	block, _ := pem.Decode([]byte(pemText))
	if block == nil {
		return nil, errors.New("not a PEM block")
	}
	if block.Type != "CERTIFICATE REQUEST" && block.Type != "NEW CERTIFICATE REQUEST" {
		return nil, fmt.Errorf("unexpected PEM type %q; want CERTIFICATE REQUEST", block.Type)
	}
	csr, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	if err := csr.CheckSignature(); err != nil {
		return nil, fmt.Errorf("verify self-signature: %w", err)
	}
	spki, err := x509.MarshalPKIXPublicKey(csr.PublicKey)
	if err != nil {
		return nil, fmt.Errorf("marshal SPKI: %w", err)
	}
	return spki, nil
}

func writePairingError(w http.ResponseWriter, r *http.Request, err error) {
	var ce *connect.Error
	if errors.As(err, &ce) {
		writeFailure(w, r, connectCodeToHTTP(ce.Code()), ce.Unwrap())
		return
	}
	writeFailure(w, r, http.StatusInternalServerError, err)
}

// writeFailure answers r when err came of it. status is for an error about what the caller
// has sent. package fault says which one that is, and what the others become.
func writeFailure(w http.ResponseWriter, r *http.Request, status int, err error) {
	a := fault.Of(r, status, "", err)
	writeJSONError(w, a.Status, a.Message)
}

// writeBodyError answers a request whose body cannot be read. The daemon asks again after a
// 408, and takes a 400 as the last word.
func writeBodyError(w http.ResponseWriter, r *http.Request, err error) {
	if server.Late(err) {
		writeFailure(w, r, http.StatusRequestTimeout, err)
		return
	}
	writeFailure(w, r, http.StatusBadRequest, fmt.Errorf("malformed json: %w", err))
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// connectCodeToHTTP maps Connect codes to the closest HTTP status the
// daemon (which only speaks REST) understands.
func connectCodeToHTTP(c connect.Code) int {
	switch c {
	case connect.CodeInvalidArgument:
		return http.StatusBadRequest
	case connect.CodeUnauthenticated:
		return http.StatusUnauthorized
	case connect.CodePermissionDenied:
		return http.StatusForbidden
	case connect.CodeNotFound:
		return http.StatusNotFound
	case connect.CodeAlreadyExists:
		return http.StatusConflict
	case connect.CodeResourceExhausted:
		return http.StatusTooManyRequests
	case connect.CodeFailedPrecondition:
		return http.StatusPreconditionFailed
	case connect.CodeDeadlineExceeded:
		return http.StatusGatewayTimeout
	case connect.CodeUnavailable:
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}
