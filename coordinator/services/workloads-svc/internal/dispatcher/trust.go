package dispatcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// RemoteTrust asks providers-svc each time, and keeps nothing: an administrator
// who takes the mark from a Mac expects that it gets no private code from then on.
func RemoteTrust(providersURL, serviceToken string) func(ctx context.Context, providerID string) (Trust, error) {
	client := &http.Client{Timeout: 2 * time.Second, Transport: svcauth.Transport(serviceToken, nil)}
	return func(ctx context.Context, providerID string) (Trust, error) {
		if providersURL == "" {
			return Trust{}, errors.New("PROVIDERS_SVC_URL is not configured")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet,
			strings.TrimRight(providersURL, "/")+"/internal/v1/providers/"+url.PathEscape(providerID)+"/build-trust", nil)
		if err != nil {
			return Trust{}, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return Trust{}, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK { // 404 also from a providers-svc from before ADR 0003
			return Trust{}, fmt.Errorf("providers-svc answered %s", resp.Status)
		}
		var t Trust
		return t, json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&t)
	}
}
