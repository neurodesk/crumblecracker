//go:build windows && amd64

package whp

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/tinyrange/crumblecracker/internal/core/amd64vm"
	"github.com/tinyrange/crumblecracker/internal/core/vmruntime"
)

func TestBootMADTMarksVirtioIRQsLevelTriggered(t *testing.T) {
	body := buildBootMADT(1)
	overrides := make(map[byte]uint16)
	for offset := 28; offset+2 <= len(body); {
		length := int(body[offset+1])
		if length < 2 || offset+length > len(body) {
			t.Fatalf("invalid MADT entry at offset %d", offset)
		}
		if body[offset] == 2 && length == 10 {
			overrides[body[offset+3]] = binary.LittleEndian.Uint16(body[offset+8:])
		}
		offset += length
	}
	for irq := byte(amd64vm.RootFSIRQ); irq <= amd64vm.PointerIRQ; irq++ {
		if flags := overrides[irq]; flags != 0x000d {
			t.Fatalf("IRQ %d override flags = %#x, want active-high level-triggered", irq, flags)
		}
	}
}

func TestInstallBootACPIIncludesFADTAndS5DSDT(t *testing.T) {
	mem := make([]byte, whpACPITableAddress+0x10000)
	if err := installBootACPI(mem, 4); err != nil {
		t.Fatalf("installBootACPI: %v", err)
	}
	rsdp := mem[whpACPIRSDPAddress : whpACPIRSDPAddress+36]
	if string(rsdp[0:8]) != "RSD PTR " {
		t.Fatalf("unexpected RSDP signature %q", rsdp[0:8])
	}
	if acpiChecksum(rsdp[:20]) != 0 || acpiChecksum(rsdp) != 0 {
		t.Fatal("invalid RSDP checksum")
	}
	xsdtAddr := binary.LittleEndian.Uint64(rsdp[24:32])
	xsdtLen := binary.LittleEndian.Uint32(mem[xsdtAddr+4 : xsdtAddr+8])
	xsdt := mem[xsdtAddr : xsdtAddr+uint64(xsdtLen)]
	if string(xsdt[0:4]) != "XSDT" || acpiChecksum(xsdt) != 0 {
		t.Fatalf("invalid XSDT header/checksum: %q", xsdt[0:4])
	}

	var fadtAddr uint64
	signatures := map[string]bool{}
	for off := uint64(36); off+8 <= uint64(xsdtLen); off += 8 {
		addr := binary.LittleEndian.Uint64(xsdt[off : off+8])
		length := binary.LittleEndian.Uint32(mem[addr+4 : addr+8])
		tbl := mem[addr : addr+uint64(length)]
		sig := string(tbl[0:4])
		if acpiChecksum(tbl) != 0 {
			t.Fatalf("table %s has invalid checksum", sig)
		}
		signatures[sig] = true
		if sig == "FACP" {
			fadtAddr = addr
		}
	}
	for _, want := range []string{"FACP", "APIC", "HPET"} {
		if !signatures[want] {
			t.Fatalf("XSDT missing %s table (got %v)", want, signatures)
		}
	}

	fadtLen := binary.LittleEndian.Uint32(mem[fadtAddr+4 : fadtAddr+8])
	fadt := mem[fadtAddr : fadtAddr+uint64(fadtLen)]
	pm1Evt := binary.LittleEndian.Uint32(fadt[56:60])
	pm1Cnt := binary.LittleEndian.Uint32(fadt[64:68])
	if pm1Evt != acpiPM1EventPort || pm1Cnt != acpiPM1ControlPort {
		t.Fatalf("FADT PM1 ports = (%#x, %#x), want (%#x, %#x)", pm1Evt, pm1Cnt, acpiPM1EventPort, acpiPM1ControlPort)
	}
	dsdtAddr := binary.LittleEndian.Uint64(fadt[140:148])
	dsdtLen := binary.LittleEndian.Uint32(mem[dsdtAddr+4 : dsdtAddr+8])
	dsdt := mem[dsdtAddr : dsdtAddr+uint64(dsdtLen)]
	if string(dsdt[0:4]) != "DSDT" || acpiChecksum(dsdt) != 0 {
		t.Fatalf("invalid DSDT table: %q", dsdt[0:4])
	}
	wantS5 := []byte{0x08, '_', 'S', '5', '_', 0x12, 0x08, 0x04, 0x0a, 0x05, 0x0a, 0x05, 0x00, 0x00}
	if !bytes.Equal(dsdt[36:], wantS5) {
		t.Fatalf("DSDT body = %x, want %x", dsdt[36:], wantS5)
	}
}

func TestInstallBootACPIWithoutPoweroffOmitsFADT(t *testing.T) {
	mem := make([]byte, whpACPITableAddress+0x10000)
	if err := installBootACPIWithOptions(mem, 1, false); err != nil {
		t.Fatalf("installBootACPIWithOptions: %v", err)
	}
	rsdp := mem[whpACPIRSDPAddress : whpACPIRSDPAddress+36]
	xsdtAddr := binary.LittleEndian.Uint64(rsdp[24:32])
	xsdtLen := binary.LittleEndian.Uint32(mem[xsdtAddr+4 : xsdtAddr+8])
	xsdt := mem[xsdtAddr : xsdtAddr+uint64(xsdtLen)]
	signatures := map[string]bool{}
	for off := uint64(36); off+8 <= uint64(xsdtLen); off += 8 {
		addr := binary.LittleEndian.Uint64(xsdt[off : off+8])
		length := binary.LittleEndian.Uint32(mem[addr+4 : addr+8])
		tbl := mem[addr : addr+uint64(length)]
		if acpiChecksum(tbl) != 0 {
			t.Fatalf("table %s has invalid checksum", string(tbl[0:4]))
		}
		signatures[string(tbl[0:4])] = true
	}
	if signatures["FACP"] {
		t.Fatalf("XSDT unexpectedly included FACP when poweroff ACPI disabled: %v", signatures)
	}
	if !signatures["APIC"] || !signatures["HPET"] {
		t.Fatalf("XSDT missing APIC or HPET: %v", signatures)
	}
}

func TestBootPlatformAttachesACPIPMForPoweroff(t *testing.T) {
	platform := newBootPlatform(nil, nil)
	defer platform.Close()

	// Persist PM1 enable register and read back.
	if err := platform.WriteIO(acpiPM1EventPort+2, []byte{0x30, 0x01}); err != nil {
		t.Fatalf("write PM1 enable: %v", err)
	}
	buf := make([]byte, 2)
	if err := platform.ReadIO(acpiPM1EventPort+2, buf); err != nil {
		t.Fatalf("read PM1 enable: %v", err)
	}
	if buf[0] != 0x30 || buf[1] != 0x01 {
		t.Fatalf("PM1 enable = %x, want 3001", buf)
	}

	// S5 poweroff write: SLP_TYP=5 (bits 10..12) | SLP_EN (bit 13) = 0x3400.
	err := platform.WriteIO(acpiPM1ControlPort, []byte{0x00, 0x34})
	if !errors.Is(err, errGuestPoweroff) {
		t.Fatalf("PM1 control S5 write err = %v, want errGuestPoweroff", err)
	}
}

func TestSessionDoneBroadcastsToAllWaiters(t *testing.T) {
	done := newSessionDone()
	wantErr := errors.New("boom")

	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- done.wait()
		}()
	}
	done.finish(wantErr)
	done.finish(errors.New("ignored second finish"))
	wg.Wait()
	close(errs)
	for err := range errs {
		if !errors.Is(err, wantErr) {
			t.Fatalf("wait() = %v, want %v", err, wantErr)
		}
	}
}

func TestWaitForTranscriptCommandPrefersCompletedResultOverExitAndCancel(t *testing.T) {
	const (
		cmdID  = "42"
		marker = "__CCX3_EXIT__:42:0\n"
	)
	predicate := func(text string) bool {
		return strings.Contains(text, marker)
	}

	t.Run("session exited with completed transcript", func(t *testing.T) {
		transcript := vmruntime.NewSerialTranscript()
		defer transcript.RetainFrom(0)()
		_, _ = transcript.Write([]byte("ok\n" + marker))
		done := newSessionDone()
		done.finish(nil)
		session := &ManagedSession{transcript: transcript, done: done}

		got, err := session.waitForTranscriptCommand(context.Background(), 0, cmdID, predicate)
		if err != nil {
			t.Fatalf("waitForTranscriptCommand() err = %v, want nil", err)
		}
		if !strings.Contains(got, marker) {
			t.Fatalf("segment = %q, want marker %q", got, marker)
		}
	})

	t.Run("context cancelled with completed transcript", func(t *testing.T) {
		transcript := vmruntime.NewSerialTranscript()
		defer transcript.RetainFrom(0)()
		_, _ = transcript.Write([]byte("ok\n" + marker))
		done := newSessionDone()
		session := &ManagedSession{transcript: transcript, done: done}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		got, err := session.waitForTranscriptCommand(ctx, 0, cmdID, predicate)
		if err != nil {
			t.Fatalf("waitForTranscriptCommand() err = %v, want nil", err)
		}
		if !strings.Contains(got, marker) {
			t.Fatalf("segment = %q, want marker %q", got, marker)
		}
	})
}
