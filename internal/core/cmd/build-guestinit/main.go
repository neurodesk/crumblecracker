package main

import (
	"compress/gzip"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func main() {
	arch := flag.String("arch", runtime.GOARCH, "target architecture for Linux guest init payload (amd64, arm64, or all)")
	flag.Parse()

	var arches []string
	switch *arch {
	case "amd64", "arm64":
		arches = []string{*arch}
	case "all":
		arches = []string{"arm64", "amd64"}
	default:
		fmt.Fprintf(os.Stderr, "build-guestinit: unsupported architecture %q\n", *arch)
		os.Exit(2)
	}

	for _, targetArch := range arches {
		output := filepath.Join("internal", "core", "guestinit", "guest-init-linux-"+targetArch+".gz")
		if err := buildPayload("linux", targetArch, "./internal/core/cmd/init", output); err != nil {
			fmt.Fprintln(os.Stderr, "build-guestinit:", err)
			os.Exit(1)
		}
	}
}

func buildPayload(goos, goarch, pkg, output string) error {
	if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
		return err
	}
	rawTmp := output + ".elf.tmp"
	gzTmp := output + ".tmp"
	_ = os.Remove(rawTmp)
	_ = os.Remove(gzTmp)
	defer os.Remove(rawTmp)

	cmd := exec.Command("go", "build", "-buildvcs=false", "-trimpath", "-ldflags=-s -w", "-o", rawTmp, pkg)
	cmd.Env = append(withoutGoTarget(os.Environ()), "CGO_ENABLED=0", "GOOS="+goos, "GOARCH="+goarch)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("build %s/%s %s: %w", goos, goarch, pkg, err)
	}
	if err := compressDeterministic(rawTmp, gzTmp); err != nil {
		_ = os.Remove(gzTmp)
		return fmt.Errorf("compress %s/%s %s: %w", goos, goarch, pkg, err)
	}
	if err := os.Rename(gzTmp, output); err != nil {
		_ = os.Remove(gzTmp)
		return err
	}
	return nil
}

func compressDeterministic(srcPath, dstPath string) error {
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	gw, err := gzip.NewWriterLevel(out, gzip.BestCompression)
	if err != nil {
		_ = out.Close()
		return err
	}
	// Keep gzip header deterministic across builds.
	gw.Header = gzip.Header{OS: 255}
	if _, err := io.Copy(gw, in); err != nil {
		_ = gw.Close()
		_ = out.Close()
		return err
	}
	if err := gw.Close(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func withoutGoTarget(env []string) []string {
	out := make([]string, 0, len(env))
	for _, item := range env {
		key, _, _ := strings.Cut(item, "=")
		if key == "GOOS" || key == "GOARCH" || key == "CGO_ENABLED" {
			continue
		}
		out = append(out, item)
	}
	return out
}
