package virtio

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// countingReader yields a position-dependent byte stream and records the
// largest buffer it was asked to fill.
type countingReader struct {
	offset  int
	largest int
}

func (r *countingReader) Read(p []byte) (int, error) {
	r.largest = max(r.largest, len(p))
	for i := range p {
		p[i] = rngTestByte(r.offset + i)
	}
	r.offset += len(p)
	return len(p), nil
}

func rngTestByte(i int) byte { return byte(i%251) + 1 }

func TestRNGFillsLargeDescriptorInBoundedChunks(t *testing.T) {
	const (
		descAddr  = 0x1000
		availAddr = 0x2000
		usedAddr  = 0x3000
		dataAddr  = 0x4000
		length    = 3*rngChunkBytes + 123
	)
	mem := make(testGuestMemory, dataAddr+length+16)
	writeDesc(mem, descAddr, dataAddr, length, descFWrite, 0)
	binary.LittleEndian.PutUint16(mem[availAddr+2:], 1)

	reader := &countingReader{}
	dev := NewRNG(0, 0x1000, 5)
	dev.Reader = reader
	dev.Attach(mem, &testIRQ{})
	dev.queue = queue{size: 8, ready: true, descAddr: descAddr, availAddr: availAddr, usedAddr: usedAddr}

	if err := dev.Write(regQueueNotify, 4, rngQueue); err != nil {
		t.Fatalf("notify: %v", err)
	}

	want := make([]byte, length)
	for i := range want {
		want[i] = rngTestByte(i)
	}
	if !bytes.Equal(mem[dataAddr:dataAddr+length], want) {
		t.Fatal("guest buffer does not match the random stream")
	}
	if !bytes.Equal(mem[dataAddr+length:], make([]byte, 16)) {
		t.Fatal("device wrote past the descriptor")
	}
	if reader.largest > rngChunkBytes {
		t.Fatalf("largest host buffer = %d bytes, want at most %d", reader.largest, rngChunkBytes)
	}
	if got := binary.LittleEndian.Uint32(mem[usedAddr+8:]); got != length {
		t.Fatalf("used length = %d, want %d", got, length)
	}
}
