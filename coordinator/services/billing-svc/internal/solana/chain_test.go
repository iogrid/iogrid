package solana

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestIsEphemeralRPCErr covers the retry classification table. Adding a new
// matcher? Add a row here first.
func TestIsEphemeralRPCErr(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{errors.New("blockhash not found"), true},
		{errors.New("BLOCKHASH NOT FOUND"), true},
		{errors.New("dial tcp: i/o timeout"), true},
		{errors.New("context deadline exceeded"), true},
		{errors.New("connection reset by peer"), true},
		{errors.New("EOF"), true},
		{errors.New("HTTP 503: bad gateway"), true},
		{errors.New("HTTP 429: rate limit exceeded"), true},
		{errors.New("Node is behind by 200 slots"), true},
		{errors.New("invalid transaction signature"), false},
		{errors.New("insufficient funds for rent"), false},
		{nil, false},
	}
	for _, c := range cases {
		got := isEphemeralRPCErr(c.err)
		if got != c.want {
			t.Errorf("isEphemeralRPCErr(%v) = %v, want %v", c.err, got, c.want)
		}
	}
}

func TestRPCAddressIsUsedButNotInErrors(t *testing.T) {
	var path, login string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if to := r.URL.Query().Get("to"); to != "" {
			http.Redirect(w, r, to, http.StatusTemporaryRedirect)
			return
		}
		user, password, _ := r.BasicAuth()
		path, login = r.Method+" "+r.URL.String(), user+":"+password
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"value":{"blockhash":"b","lastValidBlockHeight":7}}}`)
	}))
	host := strings.TrimPrefix(srv.URL, "http://")
	type try struct{ addr, path, login string }
	tries := []try{
		{"http://" + host, "POST /", ":"},
		{"http://" + host + "?api-key=s3cr3t", "POST /?api-key=s3cr3t", ":"},
		{"http://" + host + "/v2/s3cr3t%2Fx/?k=a%2Bb", "POST /v2/s3cr3t%2Fx/?k=a%2Bb", ":"},
		{"http://user:s3cr3t%2F@" + host + "/x", "POST /x", "user:s3cr3t/"},
		{"http://s3cr3t@" + host, "POST /", "s3cr3t:"},
		{"http://" + host + "/?to=/s3cr3t", "POST /s3cr3t", ":"},
	}
	for _, c := range tries {
		hash, height, err := newChainClient(c.addr, nil).LatestBlockhash(context.Background())
		if err != nil || hash != "b" || height != 7 {
			t.Errorf("%s: %q %d %v", c.addr, hash, height, err)
		}
		if path != c.path || login != c.login {
			t.Errorf("%s: the call was %s with the login %s", c.addr, path, login)
		}
	}

	away := try{addr: "http://" + host + "/?to=http://127.0.0.1:1/s3cr3t"}
	if _, _, err := newChainClient(away.addr, nil).LatestBlockhash(context.Background()); err == nil || strings.Contains(err.Error(), "s3cr3t") {
		t.Errorf("%s: the error is %v", away.addr, err)
	}
	srv.Close()
	for _, c := range append(tries,
		try{addr: "http://user:s3cr3t/x@" + host},
		try{addr: "http://user:pa@s3cr3t/x@" + host},
		try{addr: "http://user:/s3cr3t@x"},
		try{addr: "s3cr3t"},
	) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_, _, err := newChainClient(c.addr, nil).LatestBlockhash(ctx)
		cancel()
		if err == nil || strings.Contains(err.Error(), "s3cr3t") {
			t.Errorf("%s: the error is %v", c.addr, err)
		}
	}
}

// TestBackoff_Bounded ensures the exponential backoff has a sane ceiling
// (so we don't sleep for hours after many retries).
func TestBackoff_Bounded(t *testing.T) {
	for i := 1; i <= 20; i++ {
		d := backoff(i)
		if d > 4*time.Second {
			t.Errorf("backoff(%d) = %v exceeds ceiling 4s", i, d)
		}
		if d < 250*time.Millisecond {
			t.Errorf("backoff(%d) = %v below floor 250ms", i, d)
		}
	}
}

// TestSleepCtx_CancelFires — sleepCtx returns false when ctx is cancelled.
func TestSleepCtx_CancelFires(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if sleepCtx(ctx, 100*time.Millisecond) {
		t.Errorf("expected false on cancelled ctx")
	}
}
