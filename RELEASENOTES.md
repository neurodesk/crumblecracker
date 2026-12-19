# CrumbleCracker v0.11.0

This release switches NeurodeskAppX to the standard multi-arch Neurodesktop
image (`ghcr.io/neurodesk/neurodesktop:latest`) with built-in Glass VirGL
acceleration for nested OpenGL containers, adds GPU acceleration on Linux and
Windows x64, and improves GPU boot diagnostics and fallback.

## NeurodeskAppX highlights

- **Standard Neurodesktop default image:** NeurodeskAppX now defaults to
  `ghcr.io/neurodesk/neurodesktop:latest` (`linux/amd64` and `linux/arm64`),
  which includes the Glass VirGL bridge (`neurodesktop-virgl.service`),
  Glass-isolated Apptainer/Singularity wrappers, and isolated root Xorg shader
  caching out of the box.
- **GPU acceleration across platforms:** Experimental VirGL acceleration is now
  enabled on macOS Apple Silicon, Linux x64, and Windows x64 (with optimized
  VirGL readback and verified DRI3 on Windows).
- **Automatic GPU boot diagnostics and software fallback:** Failed GPU boot
  steps report structured diagnostics, log per-session details, and retry Auto
  mode cleanly in software rendering.
- **Jupyter-first native sessions:** Headless and desktop sessions support
  Jupyter-first startup without launching LXDE until requested, preserving guest
  ownership when preparing Jupyter paths.

## Runtime & desktop improvements

- Polish native Glass startup, window restore, and high-DPI rendering.
- Fix amd64 KVM PIT routing and TSC-deadline detection on Linux hosts.
- Fix `mountedFS` shadowing of mounts over existing directories, resolve
  symlinked `passthroughFS` roots, and skip symlink ADS lookups on Windows.

## Downloads and upgrading

Both apps are available for macOS Apple Silicon, Windows x64, Linux x64, and
Linux ARM64. Linux requires KVM; Windows requires Windows Hypervisor Platform.
macOS downloads are signed and notarized.

Close the app before replacing it. Preserve its settings, shared folders, and
persistent home data. Existing VM names, homes, and data locations are unchanged.
Download from the [Neurodesk CrumbleCracker releases](https://github.com/neurodesk/crumblecracker/releases)
and verify the original download filenames against `checksums.txt` below.
