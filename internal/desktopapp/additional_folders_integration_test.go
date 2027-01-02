package desktopapp

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	client "github.com/tinyrange/crumblecracker/internal/protocol"
	appruntime "github.com/tinyrange/crumblecracker/internal/runtime"
)

// Opt-in: downloads an Alpine image and kernel into a private temporary cache
// and boots one VM which shares only temporary directories.
func TestAdditionalFoldersGuestIntegration(t *testing.T) {
	if testing.Short() || os.Getenv("CRUMBLECRACKER_ALPINE_SMOKE") != "1" {
		t.Skip("set CRUMBLECRACKER_ALPINE_SMOKE=1 to download and boot an isolated Alpine VM")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	r, err := appruntime.New(appruntime.Options{CacheDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := r.ShutdownContext(ctx); err != nil {
			t.Errorf("shutdown: %v", err)
		}
	})
	if err := r.PullImageStreamContext(ctx, "folders-smoke", client.PullImageRequest{Source: "alpine:3.23", Prefetch: true}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.PrepareKernel(ctx, func(client.ProgressEvent) {}); err != nil {
		t.Fatal(err)
	}

	folders := testFolders(t)
	boot := namedDirectory(t, "boot")
	if err := folders.Add(boot, ""); err != nil {
		t.Fatal(err)
	}
	shares, generation := folders.Boot()
	state, err := r.CreateInstanceStreamWithIDContext(ctx, "folders-smoke", client.CreateInstanceRequest{Image: "folders-smoke", DefaultUser: "root", Shares: shares, MemoryMB: 512, CPUs: 1, TimeoutSeconds: 45}, nil)
	if err != nil {
		t.Fatal(err)
	}
	folders.Running(generation, func(share client.ShareMount) error {
		return r.AddShareWithIDContext(ctx, state.ID, share)
	})
	run := func(command string) {
		t.Helper()
		response, err := r.RunInContext(ctx, state.ID, client.RunRequest{Command: []string{"/bin/sh", "-c", command}, User: "root", TimeoutSeconds: 10})
		if err != nil || response.ExitCode != 0 {
			t.Fatalf("%s: %+v %v", command, response, err)
		}
	}
	// Look at the parent first, so the hot mount has to appear after the guest
	// has already seen that it was absent.
	run("test ! -e /mnt/host/second; ls /mnt /mnt/host >/dev/null; printf boot > /mnt/host/boot/result")
	for _, name := range []string{"first", "second"} {
		dir := namedDirectory(t, name)
		if err := os.WriteFile(filepath.Join(dir, "from-host"), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := folders.Add(dir, ""); err != nil {
			t.Fatal(err)
		}
		run("test \"$(cat /mnt/host/" + name + "/from-host)\" = " + name + " && printf " + name + " > /mnt/host/" + name + "/result && ls /mnt/host | grep -qx " + name)
		if data, err := os.ReadFile(filepath.Join(dir, "result")); err != nil || string(data) != name {
			t.Fatalf("%s write-through: %q %v", name, data, err)
		}
	}
	if data, err := os.ReadFile(filepath.Join(boot, "result")); err != nil || string(data) != "boot" {
		t.Fatalf("boot write-through: %q %v", data, err)
	}
}
