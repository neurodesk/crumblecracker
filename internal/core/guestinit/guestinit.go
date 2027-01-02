package guestinit

import (
	"bytes"
	"context"
	"debug/elf"
	"fmt"
	"runtime"
)

func Build(ctx context.Context, cacheDir string) ([]byte, error) {
	return BuildForArch(ctx, cacheDir, runtime.GOARCH)
}

func BuildForArch(ctx context.Context, cacheDir, goarch string) ([]byte, error) {
	_ = cacheDir
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	payload, err := loadEmbeddedPayload(goarch)
	if err != nil {
		return nil, err
	}
	return append([]byte(nil), payload...), nil
}

func validateGuestInitPayload(goarch string, payload []byte) error {
	if len(payload) == 0 {
		return fmt.Errorf("guest init payload for %q is empty", goarch)
	}
	var wantMachine elf.Machine
	switch goarch {
	case "amd64":
		wantMachine = elf.EM_X86_64
	case "arm64":
		wantMachine = elf.EM_AARCH64
	default:
		return fmt.Errorf("unsupported guest init architecture %q", goarch)
	}
	file, err := elf.NewFile(bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("guest init payload for %q is not a valid ELF: %w", goarch, err)
	}
	defer file.Close()
	if file.Class != elf.ELFCLASS64 || file.Data != elf.ELFDATA2LSB {
		return fmt.Errorf("guest init payload for %q has unexpected ELF class/endianness (%s/%s)", goarch, file.Class, file.Data)
	}
	if file.Type != elf.ET_EXEC && file.Type != elf.ET_DYN {
		return fmt.Errorf("guest init payload for %q is not an executable ELF (type %s)", goarch, file.Type)
	}
	if file.Machine != wantMachine {
		return fmt.Errorf("guest init payload for %q has ELF machine %s, want %s", goarch, file.Machine, wantMachine)
	}
	hasLoad := false
	for _, prog := range file.Progs {
		if prog.Type == elf.PT_INTERP {
			return fmt.Errorf("guest init payload for %q is dynamically linked (PT_INTERP present)", goarch)
		}
		if prog.Type == elf.PT_LOAD {
			hasLoad = true
		}
	}
	if !hasLoad {
		return fmt.Errorf("guest init payload for %q has no PT_LOAD segment", goarch)
	}
	return nil
}
