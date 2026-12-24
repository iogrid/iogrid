package s3artifact

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The gateway treats a full store differently from any other failure, so it has to know
// one.
func TestPut_KnowsAFullStore(t *testing.T) {
	for _, c := range []struct {
		status int
		code   string
		full   bool
	}{
		{400, "XMinioAdminBucketQuotaExceeded", true},
		{507, "XMinioStorageFull", true},
		{507, "SomethingNew", true},
		{403, "QuotaExceeded", true},
		{403, "AccessDenied", false},
		{400, "InvalidRequest", false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(c.status)
			fmt.Fprintf(w, "<Error><Code>%s</Code><Message>no</Message></Error>", c.code)
		}))
		s, err := NewS3(Config{Endpoint: srv.URL, Region: "us-east-1", Bucket: "builds", PathStyle: true, AccessKeyID: "id", SecretAccessKey: "key"})
		if err != nil {
			t.Fatal(err)
		}
		err = s.Put(context.Background(), "k", "", strings.NewReader("x"))
		if err == nil || errors.Is(err, ErrFull) != c.full {
			t.Errorf("%d %s: %v, want full %v", c.status, c.code, err, c.full)
		}
		srv.Close()
	}
}
