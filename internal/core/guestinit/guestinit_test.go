package guestinit

import (
	"bytes"
	"context"
	"debug/elf"
	"encoding/binary"
	"runtime"
	"testing"
)

func TestBuildForArchReturnsEmbeddedPayloadCopy(t *testing.T) {
	arch := runtime.GOARCH
	first, err := BuildForArch(context.Background(), t.TempDir(), arch)
	if err != nil {
		t.Fatalf("load embedded guest init for %s: %v", arch, err)
	}
	second, err := BuildForArch(context.Background(), t.TempDir(), arch)
	if err != nil {
		t.Fatalf("reload embedded guest init for %s: %v", arch, err)
	}
	if !bytes.Equal(first, second) {
		t.Fatalf("repeated BuildForArch(%q) returned different payloads", arch)
	}
	first[0] = 0
	third, err := BuildForArch(context.Background(), t.TempDir(), arch)
	if err != nil {
		t.Fatalf("load embedded guest init after mutation: %v", err)
	}
	if third[0] != 0x7f {
		t.Fatal("returned payload aliases cached storage")
	}
}

func TestBuildForArchRespectsCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := BuildForArch(ctx, t.TempDir(), runtime.GOARCH); err == nil {
		t.Fatal("BuildForArch with cancelled context succeeded, want error")
	}
}

func TestValidateGuestInitPayloadRejectsInvalidELF(t *testing.T) {
	if err := validateGuestInitPayload("amd64", nil); err == nil {
		t.Error("accepted empty payload")
	}
	if err := validateGuestInitPayload("amd64", []byte("\x7fELFnot-real")); err == nil {
		t.Error("accepted truncated ELF payload")
	}

	amd64Static := minimalELF64(elf.ELFCLASS64, elf.ET_EXEC, elf.EM_X86_64, true, false)
	if err := validateGuestInitPayload("amd64", amd64Static); err != nil {
		t.Fatalf("rejected valid static amd64 ELF: %v", err)
	}
	if err := validateGuestInitPayload("arm64", amd64Static); err == nil {
		t.Error("accepted amd64 ELF for arm64 target")
	}
	if err := validateGuestInitPayload("amd64", minimalELF64(elf.ELFCLASS64, elf.ET_EXEC, elf.EM_X86_64, true, true)); err == nil {
		t.Error("accepted dynamically linked ELF with PT_INTERP")
	}
	if err := validateGuestInitPayload("amd64", minimalELF32(elf.EM_X86_64)); err == nil {
		t.Error("accepted 32-bit ELF payload")
	}
	if err := validateGuestInitPayload("amd64", minimalELF64(elf.ELFCLASS64, elf.ET_REL, elf.EM_X86_64, true, false)); err == nil {
		t.Error("accepted non-executable relocatable ELF payload")
	}
	if err := validateGuestInitPayload("amd64", minimalELF64(elf.ELFCLASS64, elf.ET_EXEC, elf.EM_X86_64, false, false)); err == nil {
		t.Error("accepted ELF without PT_LOAD segment")
	}
	if err := validateGuestInitPayload("riscv64", amd64Static); err == nil {
		t.Error("accepted unsupported architecture")
	}
}

func minimalELF64(class elf.Class, typ elf.Type, machine elf.Machine, withLoad, withInterp bool) []byte {
	var phnum uint16
	if withLoad {
		phnum++
	}
	if withInterp {
		phnum++
	}
	buf := new(bytes.Buffer)
	hdr := elf.Header64{
		Ident:     [elf.EI_NIDENT]byte{0x7f, 'E', 'L', 'F', byte(class), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT)},
		Type:      uint16(typ),
		Machine:   uint16(machine),
		Version:   uint32(elf.EV_CURRENT),
		Phoff:     64,
		Ehsize:    64,
		Phentsize: 56,
		Phnum:     phnum,
	}
	_ = binary.Write(buf, binary.LittleEndian, hdr)
	if withLoad {
		_ = binary.Write(buf, binary.LittleEndian, elf.Prog64{
			Type:   uint32(elf.PT_LOAD),
			Flags:  uint32(elf.PF_R | elf.PF_X),
			Off:    0,
			Vaddr:  0x400000,
			Paddr:  0x400000,
			Filesz: 120,
			Memsz:  120,
			Align:  0x1000,
		})
	}
	if withInterp {
		_ = binary.Write(buf, binary.LittleEndian, elf.Prog64{
			Type:   uint32(elf.PT_INTERP),
			Flags:  uint32(elf.PF_R),
			Off:    0,
			Vaddr:  0x400000,
			Paddr:  0x400000,
			Filesz: 1,
			Memsz:  1,
			Align:  1,
		})
	}
	return buf.Bytes()
}

func minimalELF32(machine elf.Machine) []byte {
	buf := new(bytes.Buffer)
	hdr := elf.Header32{
		Ident:     [elf.EI_NIDENT]byte{0x7f, 'E', 'L', 'F', byte(elf.ELFCLASS32), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT)},
		Type:      uint16(elf.ET_EXEC),
		Machine:   uint16(machine),
		Version:   uint32(elf.EV_CURRENT),
		Phoff:     52,
		Ehsize:    52,
		Phentsize: 32,
		Phnum:     1,
	}
	_ = binary.Write(buf, binary.LittleEndian, hdr)
	_ = binary.Write(buf, binary.LittleEndian, elf.Prog32{
		Type:   uint32(elf.PT_LOAD),
		Flags:  uint32(elf.PF_R | elf.PF_X),
		Off:    0,
		Vaddr:  0x400000,
		Paddr:  0x400000,
		Filesz: 84,
		Memsz:  84,
		Align:  0x1000,
	})
	return buf.Bytes()
}
