package earn

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"
)

// Service is ioGrid's own address. Only a test puts another one here: as root this program takes none from outside.
var Service = "https://api.iogrid.org"

// Open are the parts that somebody can switch on today. Our service says it, so the day on which one opens needs no new
// version of this program. Without a clear answer there is none.
func Open(ctx context.Context) []string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, Service+"/api/v1/earn/open", nil)
	if err != nil {
		return []string{}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return []string{}
	}
	defer func() { _ = resp.Body.Close() }()
	var is struct {
		Open []string `json:"open"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 4<<10)).Decode(&is) != nil || is.Open == nil {
		return []string{}
	}
	return is.Open
}
