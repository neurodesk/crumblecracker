package desktopapp

import (
	"image"
	"os/exec"
	"runtime"
	"strings"

	"github.com/tinyrange/gowin/window"
)

const (
	foldersButtonWidth    = 72
	foldersPanelHeader    = 52
	foldersPanelRowHeight = 40
)

// foldersButtonBounds places the button beside "Open shared folder". It is empty
// when the title bar has no room for it.
func foldersButtonBounds(width float32, insets window.TitleBarInsets, capture, cvmfs bool) image.Rectangle {
	folder, _ := toolbarActionBounds(width, insets, capture, cvmfs)
	right := folder.Min.X - 8
	left := right - foldersButtonWidth
	if left < int(insets.Left) {
		return image.Rectangle{}
	}
	return image.Rect(left, 3, right, int(appChromeHeight)-3)
}

type foldersPanelLayout struct {
	panel  image.Rectangle
	rows   []image.Rectangle // the main folder, then one per additional folder
	remove []image.Rectangle // parallel to rows; empty where nothing can be removed
	status image.Rectangle
	add    image.Rectangle
}

func layoutFoldersPanel(width float32, button image.Rectangle, folders []additionalFolderStatus) foldersPanelLayout {
	panelWidth := min(520, max(1, int(width)-16))
	left := max(8, min(button.Min.X, int(width)-8-panelWidth))
	// The panel touches the title bar so the pointer never crosses the guest on
	// its way down, which could otherwise start relative mouse capture.
	top := int(appChromeHeight)
	var layout foldersPanelLayout
	y := top + foldersPanelHeader
	for index := 0; index <= len(folders); index++ {
		row := image.Rect(left+12, y, left+panelWidth-12, y+foldersPanelRowHeight)
		var remove image.Rectangle
		if index > 0 && folders[index-1].State != additionalFolderRemoved {
			remove = image.Rect(row.Max.X-72, y+7, row.Max.X, y+foldersPanelRowHeight-7)
		}
		layout.rows = append(layout.rows, row)
		layout.remove = append(layout.remove, remove)
		y += foldersPanelRowHeight
	}
	layout.status = image.Rect(left+12, y+2, left+panelWidth-12, y+22)
	layout.add = image.Rect(left+12, y+26, left+172, y+56)
	layout.panel = image.Rect(left, top, left+panelWidth, y+68)
	return layout
}

func (v *displayViewer) foldersButton(width float32) image.Rectangle {
	if v.folders == nil {
		return image.Rectangle{}
	}
	return foldersButtonBounds(width, v.chromeInsets, v.mouseCaptureAvailable(), v.cvmfsAvailable)
}

func (v *displayViewer) setFoldersOpen(open bool) {
	v.foldersOpen = open
	v.foldersError = ""
	if open {
		v.cvmfsExpanded = false
		v.toolbarError = ""
	}
	v.invalidatePresentedFrame()
}

// invalidatePresentedFrame forces a redraw when only host UI changed, because an
// unchanged native guest frame is otherwise not presented again.
func (v *displayViewer) invalidatePresentedFrame() {
	v.presentedGeneration = v.nativeGeneration - 1
}

// handleFoldersPanelInput owns all pointer input while the panel is open, so
// nothing reaches the guest underneath it.
func (v *displayViewer) handleFoldersPanelInput(event window.InputEvent, point image.Point, width float32) bool {
	if !v.foldersOpen {
		return false
	}
	switch event.Type {
	case window.InputEventKeyDown:
		if event.Key != window.KeyEscape {
			return false
		}
		v.setFoldersOpen(false)
		return true
	case window.InputEventScroll, window.InputEventMouseUp, window.InputEventMouseMove:
		return true
	case window.InputEventMouseDown:
	default:
		return false
	}
	// The title bar, including the button which closes the panel, still works.
	if point.Y < int(appChromeHeight) {
		return false
	}
	if event.Button != window.ButtonLeft {
		return true
	}
	folders := v.folders.List()
	layout := layoutFoldersPanel(width, v.foldersButton(width), folders)
	if !point.In(layout.panel) {
		v.setFoldersOpen(false)
		return true
	}
	if point.In(layout.add) {
		v.addSharedFolder()
		return true
	}
	for index, remove := range layout.remove {
		if point.In(remove) {
			v.foldersError = ""
			if err := v.folders.Remove(folders[index-1].Name); err != nil {
				v.foldersError = err.Error()
			}
			v.invalidatePresentedFrame()
			break
		}
	}
	return true
}

var folderPickerAvailable = func() bool {
	if runtime.GOOS != "linux" {
		return true
	}
	for _, name := range []string{"zenity", "kdialog", "yad"} {
		if _, err := exec.LookPath(name); err == nil {
			return true
		}
	}
	return false
}

func (v *displayViewer) addSharedFolder() {
	defer v.invalidatePresentedFrame()
	v.foldersError = ""
	dialog, ok := v.window.(window.FileDialogSupport)
	if !ok || !folderPickerAvailable() {
		v.foldersError = "Folder selection needs zenity, kdialog or yad on this desktop."
		return
	}
	selected := strings.TrimSpace(dialog.ShowOpenPanel(window.FileDialogTypeDirectory, nil))
	if selected == "" {
		return
	}
	if err := v.folders.Add(selected, v.settings.SharedFolder); err != nil {
		v.foldersError = err.Error()
	}
}

// fitPathTail keeps the end of a path, which identifies the folder.
func fitPathTail(value string, width, size float32) string {
	limit := max(4, int(width/(size*0.55)))
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return "…" + string(runes[len(runes)-limit+1:])
}

func additionalFolderDetail(folder additionalFolderStatus) string {
	switch folder.State {
	case additionalFolderMounted:
		return "In the VM: " + folder.guestPath()
	case additionalFolderUnavailable:
		return "Not found on this computer. Not mounted."
	case additionalFolderFailed:
		return "Could not mount. Restart the VM to retry."
	case additionalFolderRemoved:
		return "Removed. Stays at " + folder.guestPath() + " until restart."
	default:
		return "Mounts at " + folder.guestPath() + " when the VM next starts."
	}
}

func (v *displayViewer) drawFoldersPanel(backingWidth, backingHeight int, scale, width float32) {
	folders := v.folders.List()
	layout := layoutFoldersPanel(width, v.foldersButton(width), folders)
	v.drawPanel(backingWidth, backingHeight, scale, layout.panel, 10, uiBorderStrong, uiCanvas)
	for _, remove := range layout.remove {
		if !remove.Empty() {
			v.drawRoundedRect(backingWidth, backingHeight, scale, remove, 4, uiSurfaceRaised)
		}
	}
	v.drawRoundedRect(backingWidth, backingHeight, scale, layout.add, 4, uiSurfaceRaised)
	v.text.BeginDraw()
	titleX := float32(layout.panel.Min.X + 16)
	v.drawTextBold("Shared folders", titleX, float32(layout.panel.Min.Y+24), 15, uiText)
	v.drawText("The VM can read and change everything in these folders.", titleX, float32(layout.panel.Min.Y+43), 12, uiTextSecondary)
	for index, row := range layout.rows {
		host, detail := v.settings.SharedFolder, "Main folder. In the VM: "+appConfig.GuestStorageMount
		textColor := uiText
		if index > 0 {
			folder := folders[index-1]
			host, detail = folder.Path, additionalFolderDetail(folder)
			if folder.State == additionalFolderRemoved {
				textColor = uiTextSecondary
			}
		}
		textWidth := float32(row.Dx())
		if !layout.remove[index].Empty() {
			textWidth -= float32(layout.remove[index].Dx() + 8)
			v.drawCenteredTextBold("Remove", layout.remove[index], 12, uiText)
		}
		v.drawText(fitPathTail(host, textWidth, 13), float32(row.Min.X+4), float32(row.Min.Y+16), 13, textColor)
		v.drawText(fitPathTail(detail, textWidth, 12), float32(row.Min.X+4), float32(row.Min.Y+32), 12, uiTextSecondary)
	}
	if v.foldersError != "" {
		v.drawText(fitStartupText(v.foldersError, float32(layout.status.Dx()-8), 12), float32(layout.status.Min.X+4), float32(layout.status.Min.Y+15), 12, uiError)
	}
	v.drawCenteredTextBold("Add folder…", layout.add, 13, uiText)
	v.text.EndDraw()
}
