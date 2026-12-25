// Not in ../../go.work: it only starts the services, each built with its own go.mod.
module github.com/iogrid/iogrid/coordinator/tests/builds

go 1.26.12

require (
	github.com/coder/websocket v1.8.17
	github.com/iogrid/iogrid/coordinator/shared v0.0.0-00010101000000-000000000000
	github.com/jackc/pgx/v5 v5.9.2
	github.com/mr-tron/base58 v1.2.0
	golang.org/x/net v0.64.0
	gopkg.in/yaml.v3 v3.0.1
)

require (
	connectrpc.com/connect v1.18.1 // indirect
	github.com/go-chi/chi/v5 v5.5.0 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.2 // indirect
	github.com/kr/text v0.2.0 // indirect
	github.com/rogpeppe/go-internal v1.13.1 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/text v0.44.0 // indirect
	google.golang.org/protobuf v1.36.12 // indirect
)

replace github.com/iogrid/iogrid/coordinator/shared => ../../shared
