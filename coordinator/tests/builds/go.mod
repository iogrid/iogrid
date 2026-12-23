// Not in ../../go.work: it only starts the services, each built with its own go.mod.
module github.com/iogrid/iogrid/coordinator/tests/builds

go 1.23.0

toolchain go1.23.4

require (
	github.com/iogrid/iogrid/coordinator/shared v0.0.0-00010101000000-000000000000
	github.com/jackc/pgx/v5 v5.7.1
)

require (
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	golang.org/x/crypto v0.37.0 // indirect
	golang.org/x/text v0.24.0 // indirect
)

replace github.com/iogrid/iogrid/coordinator/shared => ../../shared
