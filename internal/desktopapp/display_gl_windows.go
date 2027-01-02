//go:build windows

package desktopapp

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	displayOpenGL32DLL    = windows.NewLazySystemDLL("opengl32.dll")
	displayWGLCurrentCtx  = displayOpenGL32DLL.NewProc("wglGetCurrentContext")
	displayWGLGetProcAddr = displayOpenGL32DLL.NewProc("wglGetProcAddress")
)

func checkPlatformDisplayOpenGLProcs() error {
	if err := displayOpenGL32DLL.Load(); err != nil {
		return fmt.Errorf("%w: load opengl32.dll: %w", errDisplayOpenGLUnsupported, err)
	}
	if err := displayWGLCurrentCtx.Find(); err != nil {
		return fmt.Errorf("%w: wglGetCurrentContext unavailable: %w", errDisplayOpenGLUnsupported, err)
	}
	ctx, _, _ := displayWGLCurrentCtx.Call()
	if ctx == 0 {
		return fmt.Errorf("%w: no active WGL OpenGL context", errDisplayOpenGLUnsupported)
	}
	if err := displayWGLGetProcAddr.Find(); err != nil {
		return fmt.Errorf("%w: wglGetProcAddress unavailable: %w", errDisplayOpenGLUnsupported, err)
	}
	return checkRequiredDisplayOpenGLProcs(resolveWindowsDisplayOpenGLProc)
}

func resolveWindowsDisplayOpenGLProc(name string) error {
	cname, err := windows.BytePtrFromString(name)
	if err != nil {
		return err
	}
	addr, _, _ := displayWGLGetProcAddr.Call(uintptr(unsafe.Pointer(cname)))
	// Microsoft's WGL spec reserves 0, 1, 2, 3, and -1 as failure sentinels.
	if addr > 3 && addr != ^uintptr(0) {
		return nil
	}
	proc := displayOpenGL32DLL.NewProc(name)
	if err := proc.Find(); err != nil {
		return err
	}
	return nil
}
