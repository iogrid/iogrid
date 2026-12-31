# iogrid (Python SDK) changelog

All notable changes to this package are documented here. The format is
based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and
this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Fixed
- `retry_after_seconds` says how long the server asks to wait. It was always
  empty, because the server says it in the header `Retry-After`.

## [0.1.0] — TBD

### Added
- Initial public release of the `iogrid` Python package.
- Async-first client built on `httpx`.
- Ten methods covering workload submission, lifecycle, streaming, API
  keys, usage, and invoices — see `sdks/README.md` for the matrix.
- PyPI Trusted Publishing (OIDC) — every release is signed by GitHub's
  identity and the sigstore attestation is stored on PyPI.
