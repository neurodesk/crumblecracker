# CrumbleCracker v0.11.1

This release switches NeurodeskAppX to the standard multi-arch Neurodesktop
image (`ghcr.io/neurodesk/neurodesktop:latest`) with built-in Glass VirGL
acceleration for nested OpenGL containers, adds GPU acceleration on Linux and
Windows x64, adds the embedded `ndappx-glass-v1` Glass stream endpoint, and
fixes critical Windows headless reliability issues.

## NeurodeskAppX highlights

- **Standard Neurodesktop default image:** NeurodeskAppX now defaults to
  `ghcr.io/neurodesk/neurodesktop:latest` (`linux/amd64` and `linux/arm64`),
  which includes the Glass VirGL bridge (`neurodesktop-virgl.service`),
  Glass-isolated Apptainer/Singularity wrappers, and isolated root Xorg shader
  caching out of the box.
- **Embedded Glass stream (`ndappx-glass-v1`):** Added `POST /v1/vms/{id}/glass/stream`
  for streaming framebuffer, cursor, clipboard, and input directly to embedded
  frontends without spawning a separate native OS window.
- **Windows headless reliability fixes:**
  - `GET /v1/info` now accurately reports `"home_mode": "ephemeral"` on Windows,
    omitted `home` defaults to ephemeral, and explicit persistent-home requests
    return HTTP 422 `unsupported_configuration` immediately instead of opaque
    `boot_failed`.
  - Native Glass pre-flights OpenGL 3.2+ and required WGL/`opengl32.dll` entry
    points before shader initialization, returning a structured
    `display_unavailable` error instead of panicking on OpenGL 1.1 / RDP hosts.
  - Added ACPI FADT/DSDT (`_S5`) poweroff tables and attached `ACPIPM` on WHP
    so `POST /v1/vms/{id}/stop` and `POST /v1/shutdown` complete cleanly instead
    of timing out with `504 shutdown_timeout`.
- **GPU acceleration across platforms:** Experimental VirGL acceleration is now
  enabled on macOS Apple Silicon, Linux x64, and Windows x64 (with optimized
  VirGL readback and verified DRI3 on Windows).
- **Automatic GPU boot diagnostics and software fallback:** Failed GPU boot
  steps report structured diagnostics, log per-session details, and retry Auto
  mode cleanly in software rendering.
- **Jupyter-first native sessions:** Headless and desktop sessions support
  Jupyter-first startup without launching LXDE until requested, preserving guest
  ownership when preparing Jupyter paths.

## Runtime, security & desktop improvements

- Fix release update checks to query `neurodesk/crumblecracker`, and chunk
  `virtio-rng` fills reliably.
- Polish native Glass startup, window restore, and high-DPI rendering.
- Fix amd64 KVM PIT routing and TSC-deadline detection on Linux hosts, and
  restore `windows/arm64` WHP compilation.
- Fix `mountedFS` shadowing of mounts over existing directories, resolve
  symlinked `passthroughFS` roots, and skip symlink ADS lookups on Windows.
- Upgrade `golang.org/x/crypto` and website dependencies to address critical
  CVEs, and harden GitHub Actions workflow permissions.

## Downloads and upgrading

Both apps are available for macOS Apple Silicon, Windows x64, Linux x64, and
Linux ARM64. Linux requires KVM; Windows requires Windows Hypervisor Platform.
macOS downloads are signed and notarized.

Close the app before replacing it. Preserve its settings, shared folders, and
persistent home data. Existing VM names, homes, and data locations are unchanged.
Download from the [Neurodesk CrumbleCracker releases](https://github.com/neurodesk/crumblecracker/releases)
and verify the original download filenames against `checksums.txt` below.
