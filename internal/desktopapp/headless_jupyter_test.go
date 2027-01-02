package desktopapp

import (
	"archive/tar"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestHeadlessJupyterValidation(t *testing.T) {
	server, _ := testHeadlessServer(t)
	config := server.config
	for _, tc := range []struct {
		name    string
		port    int
		user    string
		network bool
		valid   bool
	}{
		{"loopback", 18888, "jovyan", true, true},
		{"privileged", 80, "jovyan", true, false},
		{"overflow", 65536, "jovyan", true, false},
		{"root", 18888, "root", true, false},
		{"offline", 18888, "jovyan", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := headlessDefaults(config, t.TempDir())
			req.ImageID = "img_test"
			req.User = tc.user
			req.Jupyter = &headlessJupyterRequest{tc.port}
			req.Network = headlessNetwork{Enabled: tc.network}
			if got := req.validate(config); (got == nil) != tc.valid {
				t.Fatalf("validation: %v", got)
			}
		})
	}
}

func TestHeadlessDesktopInspectionRequiresAuthorizationAndPresentedWindow(t *testing.T) {
	server, _ := testHeadlessServer(t)
	id := startHeadlessTestVM(t, server)
	for _, route := range []string{"screenshot", "diagnostics"} {
		request := httptest.NewRequest("GET", "http://"+server.host+"/v1/vms/"+id+"/"+route, nil)
		response := httptest.NewRecorder()
		server.ServeHTTP(response, request)
		if response.Code != 401 {
			t.Fatalf("unauthenticated %s: %d", route, response.Code)
		}
	}
	response := testHeadlessRequest(server, "GET", "/v1/vms/"+id+"/screenshot", "", "")
	if response.Code != 409 {
		t.Fatalf("capture before presentation: %d", response.Code)
	}
}

func TestLocalArchiveMustHaveExactlyOneNativeLinuxImage(t *testing.T) {
	for _, tc := range []struct {
		name, os, arch string
		entries        int
		valid          bool
	}{
		{"native", "linux", runtime.GOARCH, 1, true},
		{"foreign", "linux", "foreign", 1, false},
		{"other-os", "windows", runtime.GOARCH, 1, false},
		{"multiple", "linux", runtime.GOARCH, 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file, err := os.Create(filepath.Join(t.TempDir(), "image.tar"))
			if err != nil {
				t.Fatal(err)
			}
			writer := tar.NewWriter(file)
			entries := []map[string]string{}
			for i := 0; i < tc.entries; i++ {
				entries = append(entries, map[string]string{"Config": "config.json"})
			}
			manifest, _ := json.Marshal(entries)
			config, _ := json.Marshal(map[string]string{"os": tc.os, "architecture": tc.arch})
			for name, data := range map[string][]byte{"manifest.json": manifest, "config.json": config} {
				if err := writer.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: int64(len(data))}); err != nil {
					t.Fatal(err)
				}
				if _, err := writer.Write(data); err != nil {
					t.Fatal(err)
				}
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			file.Close()
			if err := validateArchivePlatform(file.Name()); (err == nil) != tc.valid {
				t.Fatalf("validation: %v", err)
			}
		})
	}
}

func TestLocalArchiveRequestRejectsRelativePaths(t *testing.T) {
	s, _ := testHeadlessServer(t)
	for _, reference := range []string{"docker-archive:relative.tar", "docker-archive:", "docker-archive:/tmp/a.tar#other"} {
		body, _ := json.Marshal(map[string]string{"reference": reference})
		response := testHeadlessRequest(s, "POST", "/v1/images/pull", string(body), "")
		if response.Code == 202 {
			t.Fatalf("accepted %s", reference)
		}
	}
	// Spaces in an absolute local path are not shell arguments and must survive.
	reference := "docker-archive:" + filepath.Join(t.TempDir(), "candidate with spaces.tar")
	body, _ := json.Marshal(map[string]string{"reference": reference})
	op := waitHeadlessOperation(t, s, testHeadlessRequest(s, "POST", "/v1/images/pull", string(body), ""))
	data, _ := json.Marshal(op.Result)
	if !strings.Contains(string(data), "candidate with spaces.tar") {
		t.Fatal("archive path changed")
	}
}

func TestShareOverlapsPath(t *testing.T) {
	shares := []headlessShare{
		{HostPath: "/host/a", GuestPath: "/home/jovyan/neurodesktop-storage"},
		{HostPath: "/host/b", GuestPath: "/data"},
	}
	for _, tc := range []struct {
		target string
		want   bool
	}{
		{"/home/jovyan/neurodesktop-storage", true},
		{"/home/jovyan/neurodesktop-storage/containers", true},
		{"/home/jovyan", true},
		{"/home/jovyan/neurodesktop-storage-2", false},
		{"/neurodesktop-storage", false},
		{"/data", true},
		{"/data/sub", true},
		{"/data2", false},
	} {
		if got := shareOverlapsPath(shares, tc.target); got != tc.want {
			t.Fatalf("shareOverlapsPath(%q) = %v, want %v", tc.target, got, tc.want)
		}
	}
}

func TestBuildHeadlessShareLinkScript(t *testing.T) {
	runScript := func(t *testing.T, script string) (string, int) {
		t.Helper()
		if runtime.GOOS != "linux" {
			t.Skip("Linux guest script uses GNU ln -sT; execute on Linux hosts")
		}
		cmd := exec.Command("/bin/sh", "-c", script)
		out, err := cmd.CombinedOutput()
		if err == nil {
			return string(out), 0
		}
		if exitErr, ok := err.(*exec.ExitError); ok {
			return string(out), exitErr.ExitCode()
		}
		t.Fatalf("exec failed: %v", err)
		return "", -1
	}

	t.Run("no env var interpolation in generated script", func(t *testing.T) {
		script := buildHeadlessShareLinkScript(headlessShareLinkOptions{
			StorageSrc:      "/vmsh-neurodesktop-storage",
			StorageRoot:     "/neurodesktop-storage",
			HomeDir:         "/home/jovyan",
			DataSrc:         "/data",
			LinkStorageRoot: true,
			LinkStorageHome: true,
			LinkData:        true,
			UseRunuser:      true,
		})
		if strings.Contains(script, "ND_") {
			t.Fatalf("unexpected ND_* env override in script:\n%s", script)
		}
		if !strings.Contains(script, "ln -sT") {
			t.Fatalf("expected ln -sT in script:\n%s", script)
		}
	})

	t.Run("links empty root storage, missing home storage, and data, and is idempotent on second run", func(t *testing.T) {
		tmp := t.TempDir()
		src := filepath.Join(tmp, "vmsh-neurodesktop-storage")
		root := filepath.Join(tmp, "neurodesktop-storage")
		home := filepath.Join(tmp, "home-jovyan")
		data := filepath.Join(tmp, "data")
		for _, d := range []string{src, root, home, data} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		script := buildHeadlessShareLinkScript(headlessShareLinkOptions{
			StorageSrc:      src,
			StorageRoot:     root,
			HomeDir:         home,
			DataSrc:         data,
			LinkStorageRoot: true,
			LinkStorageHome: true,
			LinkData:        true,
			UseRunuser:      false,
		})
		for pass := 1; pass <= 2; pass++ {
			out, code := runScript(t, script)
			if code != 0 {
				t.Fatalf("pass %d failed (exit %d): %s", pass, code, out)
			}
			for _, pair := range [][2]string{
				{root, src},
				{filepath.Join(home, "neurodesktop-storage"), src},
				{filepath.Join(home, "data"), data},
			} {
				target, err := os.Readlink(pair[0])
				if err != nil || target != pair[1] {
					t.Fatalf("pass %d: expected symlink %s -> %s, got %q (err=%v)", pass, pair[0], pair[1], target, err)
				}
			}
		}
	})

	t.Run("replaces home storage only when empty or sole empty containers dir", func(t *testing.T) {
		tmp := t.TempDir()
		src := filepath.Join(tmp, "vmsh-neurodesktop-storage")
		home := filepath.Join(tmp, "home-jovyan")
		fallbackContainers := filepath.Join(home, "neurodesktop-storage", "containers")
		for _, d := range []string{src, fallbackContainers} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		script := buildHeadlessShareLinkScript(headlessShareLinkOptions{
			StorageSrc:      src,
			HomeDir:         home,
			LinkStorageHome: true,
			UseRunuser:      false,
		})
		out, code := runScript(t, script)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d: %s", code, out)
		}
		target, err := os.Readlink(filepath.Join(home, "neurodesktop-storage"))
		if err != nil || target != src {
			t.Fatalf("expected home storage symlink -> %s, got %q (err=%v)", src, target, err)
		}
	})

	t.Run("does not remove empty containers dir when sibling file exists in home storage", func(t *testing.T) {
		tmp := t.TempDir()
		src := filepath.Join(tmp, "vmsh-neurodesktop-storage")
		home := filepath.Join(tmp, "home-jovyan")
		containersDir := filepath.Join(home, "neurodesktop-storage", "containers")
		siblingFile := filepath.Join(home, "neurodesktop-storage", ".bash_history")
		for _, d := range []string{src, containersDir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(siblingFile, []byte("ls\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		script := buildHeadlessShareLinkScript(headlessShareLinkOptions{
			StorageSrc:      src,
			HomeDir:         home,
			LinkStorageHome: true,
			UseRunuser:      false,
		})
		out, code := runScript(t, script)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d: %s", code, out)
		}
		if !strings.Contains(out, "home_storage=preserved_non_empty") {
			t.Fatalf("expected preserved_non_empty diagnostic, got %q", out)
		}
		if _, err := os.Stat(containersDir); err != nil {
			t.Fatalf("empty containers dir must not be deleted when directory is kept: %v", err)
		}
		if _, err := os.Stat(siblingFile); err != nil {
			t.Fatalf("sibling file must survive: %v", err)
		}
	})

	t.Run("preserves existing custom symlink without modifying it", func(t *testing.T) {
		tmp := t.TempDir()
		src := filepath.Join(tmp, "vmsh-neurodesktop-storage")
		custom := filepath.Join(tmp, "custom")
		root := filepath.Join(tmp, "neurodesktop-storage")
		home := filepath.Join(tmp, "home-jovyan")
		for _, d := range []string{src, custom, home} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(custom, root); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(custom, filepath.Join(home, "neurodesktop-storage")); err != nil {
			t.Fatal(err)
		}
		script := buildHeadlessShareLinkScript(headlessShareLinkOptions{
			StorageSrc:      src,
			StorageRoot:     root,
			HomeDir:         home,
			LinkStorageRoot: true,
			LinkStorageHome: true,
			UseRunuser:      false,
		})
		out, code := runScript(t, script)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d: %s", code, out)
		}
		for _, p := range []string{root, filepath.Join(home, "neurodesktop-storage")} {
			target, err := os.Readlink(p)
			if err != nil || target != custom {
				t.Fatalf("expected custom symlink %s -> %s preserved, got %q (err=%v)", p, custom, target, err)
			}
		}
	})

	t.Run("skips home storage when share overlaps home storage path", func(t *testing.T) {
		tmp := t.TempDir()
		src := filepath.Join(tmp, "vmsh-neurodesktop-storage")
		home := filepath.Join(tmp, "home-jovyan")
		containersDir := filepath.Join(home, "neurodesktop-storage", "containers")
		for _, d := range []string{src, containersDir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		shares := []headlessShare{{HostPath: "/host", GuestPath: "/home/jovyan/neurodesktop-storage"}}
		script := buildHeadlessShareLinkScript(headlessShareLinkOptions{
			StorageSrc:      src,
			HomeDir:         home,
			LinkStorageHome: !shareOverlapsPath(shares, "/home/jovyan/neurodesktop-storage"),
			UseRunuser:      false,
		})
		if script != "" {
			t.Fatalf("expected empty script when home storage is overlapped by user share, got:\n%s", script)
		}
		if _, err := os.Stat(containersDir); err != nil {
			t.Fatalf("share containers dir should be untouched: %v", err)
		}
	})
}
