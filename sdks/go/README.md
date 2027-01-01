# iogrid Go SDK

Go SDK for [ioGrid](https://iogrid.org). There is no release yet: use it from this repository.

```bash
git clone https://github.com/iogrid/iogrid
# in your module:
go mod edit -replace github.com/iogrid/go-sdk=../iogrid/sdks/go
go get github.com/iogrid/go-sdk
```

Go 1.22 or newer. It needs nothing but the standard library.

## Quick start

One call works today: it opens a VPN connection. You need an [invitation](https://manassa.om/#contact),
a key and the id of your workspace. Both are at [iogrid.org/builds](https://iogrid.org/builds).

```go
package main

import (
    "context"
    "fmt"
    "log"
    "os"

    iogrid "github.com/iogrid/go-sdk"
)

func main() {
    key := os.Getenv("IOGRID_API_KEY")
    c, err := iogrid.NewClient(iogrid.Options{APIKey: key})
    if err != nil {
        log.Fatal(err)
    }

    s, err := c.RequestMobileSession(context.Background(), iogrid.RequestMobileSessionRequest{
        CustomerID:      os.Getenv("IOGRID_CUSTOMER_ID"), // the id of your workspace
        Region:          "auto",
        ClientPublicKey: os.Getenv("WG_PUBLIC_KEY"), // wg genkey | tee private.key | wg pubkey
        APIKey:          key,
    })
    if err != nil {
        log.Fatal(err)
    }
    fmt.Println(s.PeerEndpoint, s.PeerPublicKey, s.CustomerInnerCIDR)
}
```

The answer has all that a WireGuard program needs for the connection. 2 GB a month are free. A month without a limit costs 60 GRID;
it is bought in the iPhone app.

## What is not open yet

The other methods are for what cannot be ordered yet, and the server answers them with `404`:

| Methods | State |
|---|---|
| `CreateWorkload` with `BANDWIDTH`, `DOCKER` or `GPU`, and `GetWorkload`, `ListWorkloads`, `CancelWorkload`, `StreamWorkloadEvents` | refused today |
| `CreateAPIKey`, `ListAPIKeys`, `DeleteAPIKey` | not there yet: make and end keys at [iogrid.org/builds](https://iogrid.org/builds) |
| `GetUsage`, `GetInvoices` | not there yet: see [iogrid.org/balance](https://iogrid.org/balance) |

**Builds of iPhone and Android apps** can be ordered by invitation, with the tool `iogrid` or an API of their own, and
not with this SDK: [how to](../../docs/how-to/submit-ios-build.md).

## Error handling

The SDK returns an `*iogrid.Error` when the server refuses. Decide by `Status`, not by the text of the message.

```go
s, err := c.RequestMobileSession(ctx, request)
var refused *iogrid.Error
if errors.As(err, &refused) && refused.Status == http.StatusServiceUnavailable {
    fmt.Println("no computer is free in this region: try again in 15 seconds")
}
```

## Configuration

```go
iogrid.NewClient(iogrid.Options{
    APIKey:    "iog_…",                       // required
    BaseURL:   "https://api.iogrid.org",      // default
    Timeout:   30 * time.Second,              // default if HTTPClient is nil
    UserAgent: "my-app/1.0",                  // appended to the SDK UA
})
```

## Versioning

The Go SDK lives in this repository at `sdks/go/`; its module path is `github.com/iogrid/go-sdk`. We follow semver.
No version is released yet. A release is a git tag `sdks/go/vX.Y.Z`, made with the Makefile, which runs the checks first:

```bash
make -C sdks release-go VERSION=0.1.0
```

See [`../RELEASING.md`](../RELEASING.md) for the full release procedure.

## License

Apache-2.0
