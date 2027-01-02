# CrumbleCracker v0.11.2

Patch release following `v0.11.1` with Windows Hypervisor Platform (WHP)
follow-up fixes and build restoration for Windows ARM64.

## Changes since v0.11.1

- **WHP command transcript exit/cancel hardening:** `waitForTranscriptCommand`
  on Windows WHP now performs a final bounded transcript check before returning
  session exit or cancellation errors, preventing a completed guest command from
  being reported as failed when the VM exits or the context cancels in the same
  scheduler turn.
- **Restore `windows/arm64` WHP compilation:** Removed stale `whpPCSampler`
  references so `internal/core/hv/whp`, `cmd/ndappx`, and `cmd/squadvm` compile
  cleanly for `windows/arm64`.
- **WHP SMP test stability:** Hardened `TestLinuxBootsWithMultipleWHPVCPUs`
  serial marker matching against interleaved kernel log lines.

## Downloads and upgrading

Both apps are available for macOS Apple Silicon, Windows x64, Linux x64, and
Linux ARM64. Linux requires KVM; Windows requires Windows Hypervisor Platform.
macOS downloads are signed and notarized.

Close the app before replacing it. Preserve its settings, shared folders, and
persistent home data. Existing VM names, homes, and data locations are unchanged.
Download from the [Neurodesk CrumbleCracker releases](https://github.com/neurodesk/crumblecracker/releases)
and verify the original download filenames against `checksums.txt` below.
