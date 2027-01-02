# CrumbleCracker v0.11.3

Patch release following `v0.11.2` that fixes host storage visibility in
headless NeurodeskAppX sessions.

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

## Downloads and upgrading

Both apps are available for macOS Apple Silicon, Windows x64, Linux x64, and
Linux ARM64. Linux requires KVM; Windows requires Windows Hypervisor Platform.
macOS downloads are signed and notarized.

Close the app before replacing it. Preserve its settings, shared folders, and
persistent home data. Existing VM names, homes, and data locations are unchanged.
Download from the [Neurodesk CrumbleCracker releases](https://github.com/neurodesk/crumblecracker/releases)
and verify the original download filenames against `checksums.txt` below.
