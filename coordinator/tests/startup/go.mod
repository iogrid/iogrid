// Not in ../../go.work, so that the NATS server has no say in the versions of
// the libraries that the services are built with.
module github.com/iogrid/iogrid/coordinator/tests/startup

go 1.23.0

toolchain go1.23.4

require (
	connectrpc.com/connect v1.18.1
	github.com/google/uuid v1.6.0
	github.com/iogrid/iogrid/coordinator/internal/pb v0.0.0-00010101000000-000000000000
	github.com/iogrid/iogrid/coordinator/shared v0.0.0-00010101000000-000000000000
	github.com/jackc/pgx/v5 v5.7.1
	github.com/nats-io/jwt/v2 v2.5.8
	github.com/nats-io/nats-server/v2 v2.10.22
	github.com/nats-io/nats.go v1.37.0
	github.com/nats-io/nkeys v0.4.8
	github.com/redis/go-redis/v9 v9.7.0
)

require (
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/dgryski/go-rendezvous v0.0.0-20200823014737-9f7001d12a5f // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.2 // indirect
	github.com/klauspost/compress v1.17.11 // indirect
	github.com/mfridman/interpolate v0.0.2 // indirect
	github.com/minio/highwayhash v1.0.3 // indirect
	github.com/nats-io/nuid v1.0.1 // indirect
	github.com/pressly/goose/v3 v3.22.1 // indirect
	github.com/sethvargo/go-retry v0.3.0 // indirect
	go.uber.org/multierr v1.11.0 // indirect
	golang.org/x/crypto v0.37.0 // indirect
	golang.org/x/sync v0.13.0 // indirect
	golang.org/x/sys v0.32.0 // indirect
	golang.org/x/text v0.24.0 // indirect
	golang.org/x/time v0.7.0 // indirect
	google.golang.org/protobuf v1.35.1 // indirect
)

replace (
	github.com/iogrid/iogrid/coordinator/internal/pb => ../../internal/pb
	github.com/iogrid/iogrid/coordinator/shared => ../../shared
)
