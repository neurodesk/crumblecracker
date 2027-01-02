package desktopapp

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"

	client "github.com/tinyrange/crumblecracker/internal/protocol"
)

// Glass uses framebuffer readback when the renderer owns an offscreen context.
func headlessGPUSupported() bool { return platformExperimentalGPUAccelerationAvailable() }

func (d *headlessRuntimeDriver) Jupyter(id string) *headlessJupyterResult {
	d.mu.Lock()
	defer d.mu.Unlock()
	value, ok := d.jupyter[id]
	if !ok {
		return nil
	}
	return &value
}

func (d *headlessRuntimeDriver) startJupyter(ctx context.Context, id string, port int) error {
	start := time.Now()
	log := d.config.log
	log.event("jupyter_start", "vm_id", id)
	api := d.machine(id)
	script := startNeurodesktopJupyter
	response, err := api.RunInContext(ctx, id, client.RunRequest{User: "root", Command: []string{"/bin/sh", "-eu", "-c", script}, TimeoutSeconds: 300})
	log.event("jupyter_service", "vm_id", id, "exit_code", response.ExitCode, "cause", logCause(err))
	if err != nil {
		return err
	}
	if response.ExitCode != 0 {
		return headlessFailure("jupyter_start_failed", "Jupyter service failed; the image must support Jupyter-first preparation")
	}
	response, err = api.RunInContext(ctx, id, client.RunRequest{User: "jovyan", Command: []string{"cat", "/run/user/1000/neurodesktop/jupyter.token"}, TimeoutSeconds: 10})
	if err != nil {
		return err
	}
	token := strings.TrimSpace(response.Output)
	if response.ExitCode != 0 || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(token) {
		return headlessFailure("jupyter_start_failed", "Jupyter did not create a valid private token")
	}
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	probe := &http.Client{Transport: transport, Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for attempt := 1; ; attempt++ {
		request, err := http.NewRequestWithContext(ctx, "GET", base+"/api/status", nil)
		if err != nil {
			return err
		}
		request.Header.Set("Authorization", "token "+token)
		res, err := probe.Do(request)
		status := 0
		if err == nil {
			status = res.StatusCode
			_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
			res.Body.Close()
		}
		if attempt == 1 || attempt%20 == 0 || status == http.StatusOK {
			log.event("jupyter_probe", "vm_id", id, "attempt", attempt, "http_status", status, "duration_ms", time.Since(start).Milliseconds(), "cause", logCause(err))
		}
		if status == http.StatusOK {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	d.mu.Lock()
	if d.jupyter == nil {
		d.jupyter = make(map[string]headlessJupyterResult)
	}
	d.jupyter[id] = headlessJupyterResult{URL: base + "/lab", Token: token}
	d.mu.Unlock()
	return nil
}

type headlessShareLinkOptions struct {
	StorageSrc      string
	StorageRoot     string
	HomeDir         string
	DataSrc         string
	LinkStorageRoot bool
	LinkStorageHome bool
	LinkData        bool
	UseRunuser      bool
}

// shareOverlapsPath reports whether any guest share is mounted at, above, or
// below target (using POSIX path semantics). Used to avoid mutating or
// replacing paths backed by a host share (which mountedFS does not report via
// mountpoint -q).
func shareOverlapsPath(shares []headlessShare, target string) bool {
	target = path.Clean(target)
	for _, share := range shares {
		guest := path.Clean(share.GuestPath)
		if guest == target ||
			(guest != "/" && strings.HasPrefix(target, guest+"/")) ||
			(target != "/" && strings.HasPrefix(guest, target+"/")) {
			return true
		}
	}
	return false
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// buildHeadlessShareLinkScript builds a POSIX /bin/sh script that exposes
// mountedFS shares (/vmsh-neurodesktop-storage and /data) at standard
// Neurodesktop paths without relying on kernel mountpoint detection.
//
// Paths are baked in as shell-quoted literals (no runtime env overrides).
// Every step is best-effort and never deletes non-empty user directories:
// an existing ~/neurodesktop-storage is replaced only if it is empty or
// contains solely an empty non-symlink "containers" directory.
func buildHeadlessShareLinkScript(opts headlessShareLinkOptions) string {
	if !opts.LinkStorageRoot && !opts.LinkStorageHome && !opts.LinkData {
		return ""
	}
	var b strings.Builder
	b.WriteString("set -u\n")
	b.WriteString("rc=0\n")

	if opts.LinkStorageRoot && opts.StorageSrc != "" && opts.StorageRoot != "" {
		src := shellSingleQuote(opts.StorageSrc)
		root := shellSingleQuote(opts.StorageRoot)
		fmt.Fprintf(&b, `if [ -d %s ] && [ ! -L %s ] && ! mountpoint -q %s 2>/dev/null; then
	if [ ! -e %s ]; then
		ln -sT %s %s || rc=1
	elif [ -d %s ] && [ -z "$(ls -A %s 2>/dev/null)" ]; then
		(rmdir %s && ln -sT %s %s) || rc=1
	fi
fi
`, src, root, root, root, src, root, root, root, root, src, root)
	}

	if (opts.LinkStorageHome || opts.LinkData) && opts.HomeDir != "" {
		var userBody strings.Builder
		userBody.WriteString("set -u\nrc=0\n")
		if opts.LinkStorageHome && opts.StorageSrc != "" {
			src := shellSingleQuote(opts.StorageSrc)
			homeStorage := shellSingleQuote(path.Join(opts.HomeDir, "neurodesktop-storage"))
			fmt.Fprintf(&userBody, `if [ -d %s ] && [ ! -L %s ]; then
	if [ ! -e %s ]; then
		ln -sT %s %s || rc=1
	elif [ -d %s ]; then
		entries=$(ls -A %s 2>/dev/null)
		if [ -z "$entries" ]; then
			(rmdir %s && ln -sT %s %s) || rc=1
		elif [ "$entries" = "containers" ] && [ -d %s/containers ] && [ ! -L %s/containers ] && [ -z "$(ls -A %s/containers 2>/dev/null)" ]; then
			(rmdir %s/containers && rmdir %s && ln -sT %s %s) || rc=1
		else
			printf '%%s\n' 'home_storage=preserved_non_empty'
		fi
	fi
fi
`, src, homeStorage, homeStorage, src, homeStorage, homeStorage, homeStorage, homeStorage, src, homeStorage, homeStorage, homeStorage, homeStorage, homeStorage, homeStorage, src, homeStorage)
		}
		if opts.LinkData && opts.DataSrc != "" {
			dataSrc := shellSingleQuote(opts.DataSrc)
			homeData := shellSingleQuote(path.Join(opts.HomeDir, "data"))
			fmt.Fprintf(&userBody, `if [ -d %s ] && [ ! -e %s ] && [ ! -L %s ]; then
	ln -sT %s %s || rc=1
fi
`, dataSrc, homeData, homeData, dataSrc, homeData)
		}
		userBody.WriteString("exit $rc\n")

		home := shellSingleQuote(opts.HomeDir)
		quotedBody := shellSingleQuote(userBody.String())
		if opts.UseRunuser {
			fmt.Fprintf(&b, `if [ -d %s ]; then
	if command -v runuser >/dev/null 2>&1 && id -u jovyan >/dev/null 2>&1; then
		runuser -u jovyan -- /bin/sh -c %s || rc=1
	else
		/bin/sh -c %s || rc=1
	fi
fi
`, home, quotedBody, quotedBody)
		} else {
			fmt.Fprintf(&b, `if [ -d %s ]; then
	/bin/sh -c %s || rc=1
fi
`, home, quotedBody)
		}
	}

	b.WriteString("exit $rc\n")
	return b.String()
}

// The published Glass image starts this unit from its desktop launcher.
// Supply the private state that the launcher normally prepares when running
// Jupyter before Glass.
const startNeurodesktopJupyter = `
if [ "$(systemctl show --property=LoadState --value neurodesktop-prepare.service)" = not-found ] &&
   [ "$(systemctl show --property=LoadState --value neurodesktop-jupyter.service)" = loaded ]; then
	group=$(id -g jovyan)
	runtime=/run/user/1000/neurodesktop
	state=/home/jovyan/.local/state/Neurodesktop
	install -d -m 0700 -o jovyan -g "$group" /run/user/1000 "$runtime" "$runtime/jupyter"
	for dir in "$state" /home/jovyan/.local/share/jupyter /home/jovyan/.local/share/code-server/extensions; do
		if [ ! -d "$dir" ]; then
			runuser -u jovyan -- mkdir -m 0700 -p "$dir"
		fi
	done
	if [ ! -e "$state/jupyter.log" ]; then
		install -m 0600 -o jovyan -g "$group" /dev/null "$state/jupyter.log"
	fi
	install -d -m 0700 /run/ccx3-jupyter
	dropin=/run/systemd/system/neurodesktop-jupyter.service.d
	install -d -m 0755 "$dropin"
	umask 077
	token=$(od -An -v -tx1 -N32 /dev/urandom | tr -d ' \n')
	test "${#token}" -eq 64
	printf '%s\n' "$token" > /run/ccx3-jupyter/token
	install -m 0600 -o jovyan -g "$group" /run/ccx3-jupyter/token "$runtime/jupyter.token"
	printf 'JUPYTER_TOKEN=%s\nJUPYTER_RUNTIME_DIR=%s/jupyter\n' "$token" "$runtime" > /run/ccx3-jupyter/environment
	printf '[Service]\nEnvironmentFile=/run/ccx3-jupyter/environment\n' > "$dropin/95-ccx3-auth.conf"
	systemctl daemon-reload
fi
systemctl start neurodesktop-jupyter.service
`
