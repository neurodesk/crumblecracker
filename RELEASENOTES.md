# CrumbleCracker v0.11.3

Patch release following `v0.11.2` that fixes host storage visibility in
headless NeurodeskAppX sessions, cuts desktop binary sizes by ~7.8–7.9 MiB on
Linux and Windows (~4.05 MiB on macOS `.zip`), and fixes guest-init signal
handling.

## Changes since v0.11.2

- **Headless host storage & `/data` linking:** Headless sessions now expose the
  primary host storage share (`/vmsh-neurodesktop-storage`) at both
  `/neurodesktop-storage` and `/home/jovyan/neurodesktop-storage` (and link
  `/data` into `/home/jovyan/data`) before Jupyter or Glass starts, without
  relying on `mountpoint -q`.
  - Existing non-empty persistent Linux/macOS `~/neurodesktop-storage`
    directories are preserved safely (logged as `headless_storage_preserved`);
    move any files you want to keep into your host storage folder and remove
    the old in-VM `~/neurodesktop-storage` directory so the next launch links
    it automatically.
- **Smaller embedded Linux guest-init (~7.8–7.9 MiB smaller binaries):**
  Desktop builds now embed only the host architecture's Linux guest-init, built
  reproducibly (`-buildvcs=false -trimpath -ldflags="-s -w"`), gzip-compressed,
  decompressed on first use and cached, and validated as a 64-bit static ELF
  matching the target architecture. Compared to `v0.11.2`, release sizes
  dropped by 7.77–7.93 MiB on Linux/Windows and 4.05 MiB on macOS `.zip`.
- **Guest-init signal and stdin handling fixes:** `internal/core/cmd/init` now
  acknowledges managed control signals (`__CCX3_ACK__`) with `ControlID`
  deduplication and queues signals that arrive before a process starts,
  delivering them in order (non-process `fs_extract` entries still reject
  signals). Process and stdin locking are now separate, and command stdin goes
  through a 4 MiB bounded async queue, so a full 64 KiB pipe no longer stalls
  signals or the control loop. Once that queue is also full, stdin backpressure
  still applies to the control loop.
- **Dead guest-agent cleanup:** Removed unreachable pre-split `capturerelay`
  and BSD guest-agent loop code while keeping Linux cgroup process-family
  containment tested directly under root in CI.

## Downloads and upgrading

Both apps are available for macOS Apple Silicon, Windows x64, Linux x64, and
Linux ARM64. Linux requires KVM; Windows requires Windows Hypervisor Platform.
macOS downloads are signed and notarized.

Close the app before replacing it. Preserve its settings, shared folders, and
persistent home data. Existing VM names, homes, and data locations are unchanged.
Download from the [Neurodesk CrumbleCracker releases](https://github.com/neurodesk/crumblecracker/releases)
and verify the original download filenames against `checksums.txt` below.
