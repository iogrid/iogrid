module github.com/iogrid/iogrid/coordinator/cmd/dev-stub-daemon

go 1.26.12

require (
	github.com/iogrid/iogrid/coordinator/internal/pb v0.0.0-00010101000000-000000000000
	github.com/iogrid/iogrid/coordinator/shared v0.0.0-00010101000000-000000000000
	golang.org/x/net v0.64.0
	google.golang.org/protobuf v1.36.12
)

require golang.org/x/text v0.44.0 // indirect

// connectrpc.com/connect is pulled in transitively via the pb package's
// generated workloadsv1connect — we don't reference it directly.
require connectrpc.com/connect v1.18.1 // indirect

replace github.com/iogrid/iogrid/coordinator/internal/pb => ../../internal/pb

replace github.com/iogrid/iogrid/coordinator/shared => ../../shared
