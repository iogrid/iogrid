package workloadclient

import "net/http"

// WithDispatchToken adds the token build-gateway and workloads-svc share to
// every request. workloads-svc accepts a workload that belongs to a build only
// with it: any other service, or a customer behind one, could otherwise have a
// result reported for somebody else's build.
func WithDispatchToken(token string, base http.RoundTripper) http.RoundTripper {
	return dispatchToken{token: token, base: base}
}

type dispatchToken struct {
	token string
	base  http.RoundTripper
}

func (d dispatchToken) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("X-Iogrid-Dispatch-Token", d.token)
	return d.base.RoundTrip(r)
}
