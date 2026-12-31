# com.iogrid:sdk changelog

All notable changes to this artifact are documented here. The format
is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/)
and this module adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Fixed
- `IogridException.retryAfterSeconds()` says how long the server asks to wait. It was always
  empty, because the server says it in the header `Retry-After`.

## [0.1.0] — TBD

### Added
- Initial public release of `com.iogrid:sdk` on Maven Central.
- Ten methods covering workload submission, lifecycle, streaming, API
  keys, usage, and invoices — see `sdks/README.md` for the matrix.
- Built on OkHttp 4 + Jackson 2, Java 17+.
- GPG-signed jars + sources + javadoc + sigstore-verifiable provenance.
