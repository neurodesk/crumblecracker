package desktopapp

import (
	"errors"
	"fmt"
	"testing"

	"github.com/tinyrange/gowin/gl"
	"github.com/tinyrange/gowin/window"
)

type fakeDisplayGL struct {
	gl.OpenGL
	version string
}

func (f fakeDisplayGL) GetString(name uint32) string {
	if name == gl.Version {
		return f.version
	}
	return ""
}

func (f fakeDisplayGL) CreateShader(uint32) uint32 {
	panic("glCreateShader called on unsupported OpenGL context")
}

type fakeDisplayWindow struct {
	window.Window
	glAPI gl.OpenGL
}

func (w fakeDisplayWindow) GL() (gl.OpenGL, error) {
	return w.glAPI, nil
}

func TestParseOpenGLVersion(t *testing.T) {
	for _, tc := range []struct {
		input      string
		wantMajor  int
		wantMinor  int
		wantParsed bool
	}{
		{"1.1.0", 1, 1, true},
		{"2.1 Mesa 24.0", 2, 1, true},
		{"3.1.0", 3, 1, true},
		{"3.2.0", 3, 2, true},
		{"3.2 Metal - 88", 3, 2, true},
		{"4.6.0 NVIDIA 550.0", 4, 6, true},
		{"OpenGL ES 3.2", 0, 0, false},
		{"", 0, 0, false},
		{"garbage", 0, 0, false},
	} {
		major, minor, ok := parseOpenGLVersion(tc.input)
		if ok != tc.wantParsed || major != tc.wantMajor || minor != tc.wantMinor {
			t.Errorf("parseOpenGLVersion(%q) = (%d, %d, %v), want (%d, %d, %v)",
				tc.input, major, minor, ok, tc.wantMajor, tc.wantMinor, tc.wantParsed)
		}
	}
}

func TestDisplayViewerInitRejectsOpenGL11WithoutPanic(t *testing.T) {
	restore := checkPlatformDisplayOpenGLProcsFunc
	t.Cleanup(func() { checkPlatformDisplayOpenGLProcsFunc = restore })
	checkPlatformDisplayOpenGLProcsFunc = func() error { return nil }

	for _, version := range []string{"1.1.0", "2.1.0", "3.1.0", "", "OpenGL ES 3.0"} {
		t.Run("version_"+version, func(t *testing.T) {
			viewer := &displayViewer{
				window: fakeDisplayWindow{glAPI: fakeDisplayGL{version: version}},
			}
			err := viewer.init()
			if !errors.Is(err, errDisplayOpenGLUnsupported) {
				t.Fatalf("viewer.init() err = %v, want errDisplayOpenGLUnsupported", err)
			}
		})
	}
}

func TestCheckDisplayOpenGLSupportChecksPlatformProcs(t *testing.T) {
	restore := checkPlatformDisplayOpenGLProcsFunc
	t.Cleanup(func() { checkPlatformDisplayOpenGLProcsFunc = restore })

	checkPlatformDisplayOpenGLProcsFunc = func() error {
		return checkRequiredDisplayOpenGLProcs(func(name string) error {
			if name == "glCreateShader" {
				return fmt.Errorf("procedure not found")
			}
			return nil
		})
	}
	err := checkDisplayOpenGLSupport(fakeDisplayGL{version: "4.6.0"})
	if !errors.Is(err, errDisplayOpenGLUnsupported) {
		t.Fatalf("missing glCreateShader err = %v, want errDisplayOpenGLUnsupported", err)
	}

	checkPlatformDisplayOpenGLProcsFunc = func() error {
		return checkRequiredDisplayOpenGLProcs(func(string) error { return nil })
	}
	if err := checkDisplayOpenGLSupport(fakeDisplayGL{version: "3.2.0"}); err != nil {
		t.Fatalf("valid OpenGL 3.2 err = %v, want nil", err)
	}
}
