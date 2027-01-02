package desktopapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/tinyrange/crumblecracker/internal/protocol"
)

const (
	additionalFoldersFile = "shared_folders.json"
	// Neurodesk tool containers bind /mnt, so folders mounted here are visible
	// to the applications which run inside them as well as to the desktop.
	additionalFolderRoot = "/mnt/host"
	maxAdditionalFolders = 6
)

// additionalFolder is a host directory shared alongside the main shared folder.
// Name is persisted so a guest path does not move when other folders change.
type additionalFolder struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

func (f additionalFolder) guestPath() string { return path.Join(additionalFolderRoot, f.Name) }

func (f additionalFolder) share() client.ShareMount {
	return client.ShareMount{
		Source:   f.Path,
		Mount:    f.guestPath(),
		Writable: true,
		MapOwner: true,
		OwnerUID: 1000,
		OwnerGID: 1000,
		Cache:    "strict",
	}
}

type additionalFolderState uint8

const (
	additionalFolderPending additionalFolderState = iota // mounts when the VM starts
	additionalFolderMounted
	additionalFolderUnavailable // missing or unreadable on the host
	additionalFolderFailed      // the running VM refused the mount
	additionalFolderRemoved     // forgotten, but still mounted until restart
)

type additionalFolderStatus struct {
	additionalFolder
	State additionalFolderState
}

// additionalFolders tracks the saved folder list and what the current VM has
// mounted. The runtime cannot unmount a share, so a removed folder keeps its
// guest path occupied until the VM stops.
type additionalFolders struct {
	mu      sync.Mutex
	file    string
	entries []additionalFolder
	// generation identifies the VM start attempt which owns mounted and attach.
	generation uint64
	mounted    map[string]string // name to host path; nil without a VM
	attach     func(client.ShareMount) error
	failed     map[string]bool
}

func loadAdditionalFolders(dir string) (*additionalFolders, error) {
	folders := &additionalFolders{file: filepath.Join(dir, additionalFoldersFile)}
	data, err := os.ReadFile(folders.file)
	if errors.Is(err, fs.ErrNotExist) {
		return folders, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s shared folders: %w", productName(), err)
	}
	var saved []additionalFolder
	if err := json.Unmarshal(data, &saved); err != nil {
		return nil, fmt.Errorf("decode %s shared folders (%s): %w", productName(), folders.file, err)
	}
	for _, entry := range saved {
		duplicate := slices.ContainsFunc(folders.entries, func(other additionalFolder) bool {
			return other.Name == entry.Name || other.Path == entry.Path
		})
		if duplicate || len(folders.entries) == maxAdditionalFolders ||
			entry.Name != safeFolderName(entry.Name) || !filepath.IsAbs(entry.Path) {
			continue
		}
		folders.entries = append(folders.entries, entry)
	}
	return folders, nil
}

// additionalFolderName shortens a directory name into a safe guest path element.
func additionalFolderName(base string) string {
	if runes := []rune(base); len(runes) > 48 {
		base = string(runes[:48])
	}
	return safeFolderName(base)
}

// safeFolderName returns one path element which needs no quoting in a shell.
func safeFolderName(value string) string {
	name := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) || r == '.' || r == '_' {
			return r
		}
		return '-'
	}, value)
	if name = strings.Trim(name, ".-"); name == "" {
		return "folder"
	}
	return name
}

func checkSharableDirectory(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("shared folder is not a directory: %s", dir)
	}
	handle, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer handle.Close()
	if _, err := handle.Readdirnames(1); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

func sameDirectory(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	first, firstErr := os.Stat(a)
	second, secondErr := os.Stat(b)
	return firstErr == nil && secondErr == nil && os.SameFile(first, second)
}

// Add saves a host directory and, when a VM is running, mounts it immediately.
func (f *additionalFolders) Add(selected, primary string) error {
	dir, err := filepath.Abs(selected)
	if err != nil {
		return err
	}
	if err := checkSharableDirectory(dir); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if sameDirectory(dir, primary) {
		return fmt.Errorf("that is already the main shared folder")
	}
	for _, entry := range f.entries {
		if sameDirectory(dir, entry.Path) {
			return fmt.Errorf("already shared at %s", entry.guestPath())
		}
	}
	entry := additionalFolder{Path: dir}
	// Removing and re-adding a folder reuses the mount the VM still holds.
	removed := f.removedLocked()
	for _, old := range removed {
		if old.Path == dir {
			entry.Name = old.Name
		}
	}
	if entry.Name == "" {
		if len(f.entries)+len(removed) >= maxAdditionalFolders {
			if len(removed) != 0 {
				return fmt.Errorf("restart the VM before adding more folders")
			}
			return fmt.Errorf("no more than %d additional folders can be shared", maxAdditionalFolders)
		}
		entry.Name = f.unusedNameLocked(additionalFolderName(filepath.Base(dir)))
	}
	if f.attach != nil {
		if _, ok := f.mounted[entry.Name]; !ok {
			if err := f.attach(entry.share()); err != nil {
				return fmt.Errorf("mount shared folder: %w", err)
			}
			f.mounted[entry.Name] = entry.Path
		}
	}
	f.entries = append(f.entries, entry)
	if err := f.saveLocked(); err != nil {
		return fmt.Errorf("shared for this session only: %w", err)
	}
	return nil
}

// Remove forgets a folder. A running VM keeps it mounted until it stops.
func (f *additionalFolders) Remove(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	index := slices.IndexFunc(f.entries, func(entry additionalFolder) bool { return entry.Name == name })
	if index < 0 {
		return nil
	}
	previous := slices.Clone(f.entries)
	f.entries = slices.Delete(f.entries, index, index+1)
	if err := f.saveLocked(); err != nil {
		f.entries = previous
		return err
	}
	delete(f.failed, name)
	return nil
}

// Boot returns the shares for a new VM. Folders which have disappeared from the
// host are skipped, so an unplugged drive cannot prevent the VM from starting.
func (f *additionalFolders) Boot() ([]client.ShareMount, uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.generation++
	f.mounted = make(map[string]string, len(f.entries))
	f.attach = nil
	f.failed = make(map[string]bool)
	var shares []client.ShareMount
	for _, entry := range f.entries {
		if checkSharableDirectory(entry.Path) != nil {
			continue
		}
		shares = append(shares, entry.share())
		f.mounted[entry.Name] = entry.Path
	}
	return shares, f.generation
}

// Running enables immediate mounting and mounts anything added during boot.
func (f *additionalFolders) Running(generation uint64, attach func(client.ShareMount) error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if generation != f.generation || f.mounted == nil {
		return
	}
	f.attach = attach
	for _, entry := range f.entries {
		if _, ok := f.mounted[entry.Name]; ok || checkSharableDirectory(entry.Path) != nil {
			continue
		}
		if err := attach(entry.share()); err != nil {
			appConfig.log.event("shared_folder_mount_failed", "cause", logCause(err))
			f.failed[entry.Name] = true
			continue
		}
		f.mounted[entry.Name] = entry.Path
	}
}

// Stopped forgets the mounts of one VM. A late call for an earlier start
// attempt is ignored.
func (f *additionalFolders) Stopped(generation uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if generation != f.generation {
		return
	}
	f.mounted, f.attach, f.failed = nil, nil, nil
}

// List returns saved folders followed by removed folders which remain mounted.
func (f *additionalFolders) List() []additionalFolderStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	statuses := make([]additionalFolderStatus, 0, len(f.entries))
	for _, entry := range f.entries {
		status := additionalFolderStatus{additionalFolder: entry}
		if _, ok := f.mounted[entry.Name]; ok {
			status.State = additionalFolderMounted
		} else if f.failed[entry.Name] {
			status.State = additionalFolderFailed
		} else if info, err := os.Stat(entry.Path); err != nil || !info.IsDir() {
			status.State = additionalFolderUnavailable
		}
		statuses = append(statuses, status)
	}
	for _, entry := range f.removedLocked() {
		statuses = append(statuses, additionalFolderStatus{additionalFolder: entry, State: additionalFolderRemoved})
	}
	return statuses
}

func (f *additionalFolders) removedLocked() []additionalFolder {
	var removed []additionalFolder
	for name, dir := range f.mounted {
		if !slices.ContainsFunc(f.entries, func(entry additionalFolder) bool { return entry.Name == name }) {
			removed = append(removed, additionalFolder{Name: name, Path: dir})
		}
	}
	slices.SortFunc(removed, func(a, b additionalFolder) int { return strings.Compare(a.Name, b.Name) })
	return removed
}

func (f *additionalFolders) unusedNameLocked(base string) string {
	used := func(name string) bool {
		_, mounted := f.mounted[name]
		return mounted || slices.ContainsFunc(f.entries, func(entry additionalFolder) bool { return entry.Name == name })
	}
	name := base
	for suffix := 2; used(name); suffix++ {
		name = fmt.Sprintf("%s-%d", base, suffix)
	}
	return name
}

func (f *additionalFolders) saveLocked() error {
	data, err := json.MarshalIndent(f.entries, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s shared folders: %w", productName(), err)
	}
	return writeFileAtomically(f.file, append(data, '\n'), 0o600)
}
