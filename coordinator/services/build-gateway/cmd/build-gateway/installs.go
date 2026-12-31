package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/install"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/s3artifact"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// buildInstalls makes what brings apps to phones (ADR 0005). Without a database or an object
// store there is none, and the routes say so: a link that a restart forgets is worse than no
// link.
func buildInstalls(st builds.Store, storage s3artifact.Storage, svc *builds.Service, limits builds.Limits, logger *slog.Logger) *install.Service {
	db, ok := st.(install.Store)
	if !ok || storage == nil {
		logger.Warn("apps cannot be brought to a phone", slog.Bool("database", ok), slog.Bool("object_store", storage != nil))
		return nil
	}
	return install.New(install.Options{
		Store: db, Builds: svc, Storage: storage,
		Trust: trustOf(os.Getenv("PROVIDERS_SVC_URL"), os.Getenv(svcauth.EnvVar)),
		Limits: install.Limits{CustomerBytes: numberEnv(logger, "BUILD_GATEWAY_MAX_INSTALL_MB") << 20, StoredBytes: limits.StoredBytes,
			KeepSigned: time.Duration(numberEnv(logger, "BUILD_GATEWAY_RETENTION_DAYS")) * 24 * time.Hour},
		Logger: logger,
	})
}

// installBase is the address in front of /install/b in a link, and publicBase the one of this
// service as a phone reaches it.
func installBase(logger *slog.Logger) string {
	return originEnv(logger, "BUILD_GATEWAY_INSTALL_BASE_URL", "https://iogrid.org")
}

func publicBase(logger *slog.Logger) string {
	return originEnv(logger, "BUILD_GATEWAY_PUBLIC_BASE_URL", "https://build.iogrid.org")
}

func originEnv(logger *slog.Logger, name, otherwise string) string {
	base, ok := asOrigin(cmp.Or(os.Getenv(name), otherwise))
	if !ok {
		refuse(logger, name+" must be https://<host> and nothing more")
	}
	return base
}

// asOrigin returns the address as a browser names it in Origin, or false. The page behind a link
// can read an answer only if the two are the same, letter for letter. The part behind the # has the
// right to install the app, so no address without encryption.
func asOrigin(v string) (string, bool) {
	u, err := url.Parse(v)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || v != "https://"+u.Host {
		return "", false
	}
	return "https://" + strings.TrimSuffix(strings.ToLower(u.Host), ":443"), true
}

// trustOf asks providers-svc each time and keeps nothing: an administrator who takes the
// mark from a Mac expects that nothing it has built goes to an iPhone from then on.
func trustOf(providersURL, serviceToken string) func(ctx context.Context, providerID string) (install.Trust, error) {
	mac := askForMacs(providersURL, serviceToken)
	return func(ctx context.Context, providerID string) (install.Trust, error) {
		t, err := mac(ctx, providerID)
		if err != nil {
			return install.Trust{}, err
		}
		trust := install.Trust{Before: t.TrustedBefore}
		if t.Trusted {
			if t.TrustedAt == nil || t.TrustedAt.IsZero() {
				return install.Trust{}, errors.New("providers-svc does not say since when the Mac is trusted")
			}
			trust.Since = *t.TrustedAt
		}
		return trust, nil
	}
}

// ownerOf says whose Mac it is, for the money that he earns from a build: the id of a user, or ""
// for a Mac that providers-svc does not know.
func ownerOf(providersURL, serviceToken string) func(ctx context.Context, providerID string) (string, error) {
	mac := askForMacs(providersURL, serviceToken)
	return func(ctx context.Context, providerID string) (string, error) {
		m, err := mac(ctx, providerID)
		if errors.Is(err, errNoSuchMac) {
			return "", nil
		}
		if err == nil && m.OwnerUserID == "" {
			err = errors.New("providers-svc does not say whose Mac it is")
		}
		return m.OwnerUserID, err
	}
}

var errNoSuchMac = errors.New("providers-svc does not know this Mac")

// macFacts are what providers-svc says about a Mac that builds.
type macFacts struct {
	Trusted     bool       `json:"trusted"`
	TrustedAt   *time.Time `json:"trusted_at"`
	OwnerUserID string     `json:"owner_user_id"`
	// TrustedBefore are the times of the programs that were on it before it was set up again.
	TrustedBefore []install.Period `json:"trusted_before"`
}

func askForMacs(providersURL, serviceToken string) func(ctx context.Context, providerID string) (macFacts, error) {
	client := &http.Client{Timeout: 2 * time.Second, Transport: svcauth.Transport(serviceToken, nil)}
	return func(ctx context.Context, providerID string) (m macFacts, err error) {
		if providersURL == "" {
			return m, errors.New("PROVIDERS_SVC_URL is not set")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet,
			strings.TrimRight(providersURL, "/")+"/internal/v1/providers/"+url.PathEscape(providerID)+"/build-trust", nil)
		if err != nil {
			return m, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return m, err
		}
		defer func() { _ = resp.Body.Close() }()
		switch resp.StatusCode {
		case http.StatusOK:
			return m, json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&m)
		case http.StatusNotFound:
			return m, errNoSuchMac
		}
		return m, fmt.Errorf("providers-svc answered %s", resp.Status)
	}
}
