# iogrid-platform-mac

macOS-specific support code for the iogrid daemon:

- HID idle detection (no `IOKit` FFI — shells out to `ioreg` so the static binary stays `forbid(unsafe_code)`).
- Label and path of the LaunchAgent that `installer/install.sh` writes.
- macOS version and Xcode detection — `macos_major_version()`, `xcode_present()`.

## macOS version requirements

| Capability | Minimum macOS |
|---|---|
| Daemon proper (bandwidth + idle-detect + UI bridge) | macOS 13 Ventura |
| Docker workloads via Docker Desktop | macOS 13 Ventura (Docker Desktop's own minimum) |
| **iOS-build workloads via Tart** (see `iogrid-workload-ios`) | **macOS 15 Sequoia** |

`iogrid_workload_ios::runner_for` asks for the major version and does not offer `IOS_BUILD` on a host below 15 — otherwise the coordinator could send an assignment that the daemon can only ever reject. Where the owner set `ios_runner = "native"`, the version does not matter, but an Xcode must be selected.

The iOS-build runner additionally needs the following CLI tools on `$PATH`:

- `tart` — install via `brew install cirruslabs/cli/tart`
- `sshpass` — install via `brew install hudochenkov/sshpass/sshpass`
- `curl` — system-provided

The Tart default VM credentials (`admin` / `admin`) are hard-wired in `iogrid_workload_ios::TartRunner::default()`. Customers who use a different base image must override these via the `ssh_user` + `ssh_password` fields.
