package desktopapp

import (
	"encoding/json"
	"errors"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tinyrange/crumblecracker/internal/protocol"
	"github.com/tinyrange/gowin/window"
)

func testFolders(t *testing.T) *additionalFolders {
	t.Helper()
	folders, err := loadAdditionalFolders(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return folders
}

func namedDirectory(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func guestPaths(shares []client.ShareMount) []string {
	var paths []string
	for _, share := range shares {
		paths = append(paths, share.Mount)
	}
	return paths
}

func TestAdditionalFoldersGetDistinctPersistentGuestPaths(t *testing.T) {
	folders := testFolders(t)
	primary := t.TempDir()
	first, second := namedDirectory(t, "My Data"), namedDirectory(t, "My Data")
	for _, dir := range []string{first, second} {
		if err := folders.Add(dir, primary); err != nil {
			t.Fatal(err)
		}
	}
	for _, rejected := range []string{first, primary, filepath.Join(primary, "missing")} {
		if err := folders.Add(rejected, primary); err == nil {
			t.Fatalf("accepted %q", rejected)
		}
	}
	reloaded, err := loadAdditionalFolders(filepath.Dir(folders.file))
	if err != nil {
		t.Fatal(err)
	}
	shares, _ := reloaded.Boot()
	if got := guestPaths(shares); len(got) != 2 || got[0] != "/mnt/host/My-Data" || got[1] != "/mnt/host/My-Data-2" {
		t.Fatalf("guest paths = %v", got)
	}
	if shares[1].Source != second || !shares[1].Writable || !shares[1].MapOwner || shares[1].OwnerUID != 1000 {
		t.Fatalf("share = %+v", shares[1])
	}
	// Removing one folder must not move the other.
	if err := reloaded.Remove("My-Data"); err != nil {
		t.Fatal(err)
	}
	shares, _ = reloaded.Boot()
	if got := guestPaths(shares); len(got) != 1 || got[0] != "/mnt/host/My-Data-2" {
		t.Fatalf("guest paths after removal = %v", got)
	}
}

func TestAdditionalFoldersWithLongNamesSurviveReload(t *testing.T) {
	folders := testFolders(t)
	long := strings.Repeat("scan", 20)
	for range 2 {
		if err := folders.Add(namedDirectory(t, long), ""); err != nil {
			t.Fatal(err)
		}
	}
	reloaded, err := loadAdditionalFolders(filepath.Dir(folders.file))
	if err != nil {
		t.Fatal(err)
	}
	if shares, _ := reloaded.Boot(); len(shares) != 2 || shares[0].Mount == shares[1].Mount {
		t.Fatalf("folders lost on reload: %v", guestPaths(shares))
	}
}

func TestAdditionalFoldersIgnoreEditedGuestPaths(t *testing.T) {
	dir := t.TempDir()
	data := `[{"name":"../../etc","path":` + quoteJSON(t, dir) + `},{"name":"relative","path":"data"}]`
	if err := os.WriteFile(filepath.Join(dir, additionalFoldersFile), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	folders, err := loadAdditionalFolders(dir)
	if err != nil {
		t.Fatal(err)
	}
	if shares, _ := folders.Boot(); len(shares) != 0 {
		t.Fatalf("unsafe saved folders were mounted: %+v", shares)
	}
}

func TestAdditionalFoldersMountIntoRunningVM(t *testing.T) {
	folders := testFolders(t)
	early, gone := namedDirectory(t, "early"), namedDirectory(t, "gone")
	for _, dir := range []string{early, gone} {
		if err := folders.Add(dir, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	shares, generation := folders.Boot()
	if got := guestPaths(shares); len(got) != 1 || got[0] != "/mnt/host/early" {
		t.Fatalf("missing folder reached boot: %v", got)
	}
	booting := namedDirectory(t, "booting")
	if err := folders.Add(booting, ""); err != nil {
		t.Fatal(err)
	}
	var attached []client.ShareMount
	folders.Running(generation, func(share client.ShareMount) error {
		attached = append(attached, share)
		return nil
	})
	if got := guestPaths(attached); len(got) != 1 || got[0] != "/mnt/host/booting" {
		t.Fatalf("folder added during boot = %v", got)
	}
	live := namedDirectory(t, "live")
	if err := folders.Add(live, ""); err != nil {
		t.Fatal(err)
	}
	if got := guestPaths(attached); len(got) != 2 || got[1] != "/mnt/host/live" {
		t.Fatalf("live mount = %v", got)
	}

	// A removed folder stays mounted, so its guest path cannot be reused by
	// another folder until the VM stops; adding it back needs no second mount.
	if err := folders.Remove("live"); err != nil {
		t.Fatal(err)
	}
	statuses := folders.List()
	if last := statuses[len(statuses)-1]; last.Name != "live" || last.State != additionalFolderRemoved {
		t.Fatalf("removed folder hidden while mounted: %+v", statuses)
	}
	if err := folders.Add(namedDirectory(t, "live"), ""); err != nil {
		t.Fatal(err)
	}
	if got := attached[len(attached)-1].Mount; got != "/mnt/host/live-2" {
		t.Fatalf("occupied guest path reused: %s", got)
	}
	count := len(attached)
	if err := folders.Add(live, ""); err != nil {
		t.Fatal(err)
	}
	if len(attached) != count {
		t.Fatalf("mounted folder attached twice: %v", guestPaths(attached))
	}

	folders.Stopped(generation - 1)
	if err := folders.Add(namedDirectory(t, "still-running"), ""); err != nil || len(attached) != count+1 {
		t.Fatalf("stale stop disabled mounting: %v", err)
	}
	if err := folders.Add(t.TempDir(), ""); err == nil {
		t.Fatal("shared more folders than the panel holds")
	}
	if err := folders.Remove("gone"); err != nil {
		t.Fatal(err)
	}
	folders.Stopped(generation)
	if err := folders.Add(namedDirectory(t, "stopped"), ""); err != nil || len(attached) != count+1 {
		t.Fatalf("mounted into a stopped VM: %v", err)
	}
}

func TestAdditionalFolderRefusedByVMIsNotSaved(t *testing.T) {
	folders := testFolders(t)
	_, generation := folders.Boot()
	folders.Running(generation, func(client.ShareMount) error { return errors.New("refused") })
	if err := folders.Add(t.TempDir(), ""); err == nil {
		t.Fatal("mount failure was hidden")
	}
	if _, err := os.Stat(folders.file); !os.IsNotExist(err) || len(folders.List()) != 0 {
		t.Fatalf("refused folder was kept: %v %+v", err, folders.List())
	}
}

type dialogTestWindow struct {
	captureTestWindow
	selected string
}

func (w *dialogTestWindow) ShowOpenPanel(window.FileDialogType, []string) string { return w.selected }

func TestFoldersPanelManagesFoldersWithoutGuestInput(t *testing.T) {
	previous := folderPickerAvailable
	t.Cleanup(func() { folderPickerAvailable = previous })
	folderPickerAvailable = func() bool { return true }

	v, capture, session := captureViewer(t)
	dir := namedDirectory(t, "data")
	w := &dialogTestWindow{captureTestWindow: *capture, selected: dir}
	v.window = w
	v.folders = testFolders(t)
	v.settings.SharedFolder = t.TempDir()
	width := float32(w.width) / w.scale
	click := func(bounds image.Rectangle) {
		t.Helper()
		point := bounds.Min.Add(image.Pt(2, 2))
		for _, kind := range []window.InputEventType{window.InputEventMouseMove, window.InputEventMouseDown, window.InputEventMouseUp} {
			w.events = []window.InputEvent{{Type: kind, Button: window.ButtonLeft, MouseX: float32(point.X) * w.scale, MouseY: float32(point.Y) * w.scale}}
			if err := v.handleInput(); err != nil {
				t.Fatal(err)
			}
		}
	}
	layout := func() foldersPanelLayout { return layoutFoldersPanel(width, v.foldersButton(width), v.folders.List()) }

	click(v.foldersButton(width))
	if !v.foldersOpen {
		t.Fatal("toolbar button did not open the panel")
	}
	click(layout().add)
	if folders := v.folders.List(); len(folders) != 1 || folders[0].Path != dir {
		t.Fatalf("added folders = %+v", folders)
	}
	click(layout().remove[1])
	if folders := v.folders.List(); len(folders) != 0 {
		t.Fatalf("folder not removed: %+v", folders)
	}
	if len(session.pointers) != 0 {
		t.Fatalf("panel input reached the guest: %v", session.pointers)
	}
	click(image.Rect(4, 600, 5, 601))
	if v.foldersOpen || len(session.pointers) > 1 {
		t.Fatalf("outside click: open=%t guest=%v", v.foldersOpen, session.pointers)
	}
	click(v.foldersButton(width))
	w.events = []window.InputEvent{{Type: window.InputEventKeyDown, Key: window.KeyEscape}}
	if err := v.handleInput(); err != nil {
		t.Fatal(err)
	}
	if v.foldersOpen || len(session.keys) != 0 {
		t.Fatalf("escape: open=%t guest keys=%v", v.foldersOpen, session.keys)
	}
}

func TestFoldersButtonNeverOverlapsOtherTitleBarControls(t *testing.T) {
	for _, width := range []float32{480, 640, 800, 1024, 1440, 2560} {
		for _, insets := range []window.TitleBarInsets{{}, {Left: 80}, {Right: 138}} {
			for _, cvmfs := range []bool{false, true} {
				for _, capture := range []bool{false, true} {
					button := foldersButtonBounds(width, insets, capture, cvmfs)
					folder, mouse := toolbarActionBounds(width, insets, capture, cvmfs)
					if !button.Empty() && (button.Overlaps(folder) || button.Overlaps(mouse) || button.Min.X < int(insets.Left)) {
						t.Fatalf("width=%v insets=%+v button=%v folder=%v mouse=%v", width, insets, button, folder, mouse)
					}
				}
			}
		}
		if width >= 800 && foldersButtonBounds(width, window.TitleBarInsets{Left: 80}, true, true).Empty() {
			t.Fatalf("width=%v hides the folders button", width)
		}
	}
}

func quoteJSON(t *testing.T, value string) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
