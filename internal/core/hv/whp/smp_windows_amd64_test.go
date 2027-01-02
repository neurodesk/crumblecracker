//go:build windows && amd64

package whp

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tinyrange/crumblecracker/internal/core/kernel/alpine"
	"github.com/tinyrange/crumblecracker/internal/core/linux/initramfs"
)

func TestLinuxBootsWithMultipleWHPVCPUs(t *testing.T) {
	if os.Getenv("CC_TEST_WINDOWS_WHP_SMP") == "" {
		t.Skip("set CC_TEST_WINDOWS_WHP_SMP=1 to run the Windows WHP SMP boot test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	cacheRoot := filepath.Join(t.TempDir(), "kernel")
	if existing := strings.TrimSpace(os.Getenv("CC_TEST_KERNEL_CACHE")); existing != "" {
		cacheRoot = existing
	}
	kernelManager := alpine.NewManager(cacheRoot)
	if err := kernelManager.EnsureWithProgress(ctx, nil); err != nil {
		t.Fatalf("prepare Alpine Linux kernel: %v", err)
	}
	kernel, err := kernelManager.ReadKernel()
	if err != nil {
		t.Fatalf("read kernel: %v", err)
	}
	initrd := buildWHPSMPInitramfs(t)

	const (
		cpus       = 4
		marker     = "WHP_SMP_CPUS=0-3"
		bootMarker = "\nWHP_SMP_CPUS=0-3\r\n"
	)
	serial, err := BootInitramfsToMarkerWithFSAndNetAndCPUs(ctx, kernel, initrd, 512, cpus, true, bootMarker, nil, nil)
	if err != nil {
		t.Fatalf("boot %d-vCPU VM: %v\nserial:\n%s", cpus, err, serial)
	}
	if line := findSMPSerialLine(serial, marker); line != marker {
		t.Fatalf("online CPU marker = %q, want %q", line, marker)
	}
}

func findSMPSerialLine(serial, want string) string {
	first := ""
	for _, line := range strings.Split(serial, "\n") {
		line = strings.TrimSpace(line)
		if line == want {
			return line
		}
		if first == "" && strings.HasPrefix(line, "WHP_SMP_CPUS=") {
			first = line
		}
	}
	return first
}

func TestFindSMPSerialLineSkipsSplitLines(t *testing.T) {
	const want = "WHP_SMP_CPUS=0-3"
	sample := "WHP_SMP_CPUS=0[ 1.2] dmesg\r\nWHP_SMP_CPUS=0-3[ 1.3] dmesg\r\n\r\nWHP_SMP_CPUS=0-3\r\n"
	if got := findSMPSerialLine(sample, want); got != want {
		t.Fatalf("findSMPSerialLine() = %q, want %q", got, want)
	}
}

func buildWHPSMPInitramfs(t *testing.T) []byte {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "init.go")
	if err := os.WriteFile(src, []byte(whpSMPInitSource), 0o644); err != nil {
		t.Fatalf("write SMP init source: %v", err)
	}
	initPath := filepath.Join(dir, "init")
	cmd := exec.Command("go", "build", "-trimpath", "-ldflags=-s -w", "-o", initPath, src)
	cmd.Env = append(os.Environ(), "GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build SMP init: %v\n%s", err, output)
	}
	initBin, err := os.ReadFile(initPath)
	if err != nil {
		t.Fatalf("read SMP init: %v", err)
	}
	initrd, err := initramfs.Build([]initramfs.File{
		{Path: "/dev", Mode: 0o755, Type: initramfs.TypeDirectory},
		{Path: "/dev/console", Mode: 0o600, Type: initramfs.TypeCharDevice, DevMajor: 5, DevMinor: 1},
		{Path: "/dev/null", Mode: 0o666, Type: initramfs.TypeCharDevice, DevMajor: 1, DevMinor: 3},
		{Path: "/sys", Mode: 0o755, Type: initramfs.TypeDirectory},
		{Path: "/init", Mode: 0o755, Data: initBin, Type: initramfs.TypeRegular},
	})
	if err != nil {
		t.Fatalf("build SMP initramfs: %v", err)
	}
	return initrd
}

const whpSMPInitSource = `package main

import (
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"
)

func main() {
	if err := syscall.Mount("sysfs", "/sys", "sysfs", 0, ""); err != nil {
		fmt.Printf("\nWHP_SMP_ERROR=mount-sysfs:%v\n", err)
		for {
			_ = syscall.Pause()
		}
	}
	online, err := os.ReadFile("/sys/devices/system/cpu/online")
	if err != nil {
		fmt.Printf("\nWHP_SMP_ERROR=read-online:%v\n", err)
		for {
			_ = syscall.Pause()
		}
	}
	marker := fmt.Sprintf("\nWHP_SMP_CPUS=%s\n", strings.TrimSpace(string(online)))
	// Repeat emission briefly so interleaved kernel dmesg lines cannot
	// permanently split the single marker line.
	for i := 0; i < 10; i++ {
		fmt.Print(marker)
		time.Sleep(250 * time.Millisecond)
	}
	for {
		_ = syscall.Pause()
	}
}
`
