package vm

import (
	"io"
	"testing"
)

func TestBitmapRegion_ReadAt(t *testing.T) {
	tests := []struct {
		name    string
		offset  int64
		want    []byte
		wantN   int
		wantErr bool
	}{
		{"read from start", 0, []byte{0xab}, 1, false},
		{"read with offset", 1, []byte{0xcd}, 1, false},
		{"read beyond size", 3, []byte{0x00}, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bitmap := BitmapRegion([]byte{0xab, 0xcd, 0xef})

			buf := make([]byte, 1)
			gotN, err := bitmap.ReadAt(buf, tt.offset)
			if (err != nil) != tt.wantErr {
				t.Errorf("ReadAt() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if gotN != tt.wantN {
				t.Errorf("ReadAt() gotN = %v, want %v", gotN, tt.wantN)
			}
			if string(buf) != string(tt.want) {
				t.Errorf("ReadAt() got = %v, want %v", buf, tt.want)
			}
		})
	}
}

func TestBitmapRegion_WriteAt(t *testing.T) {
	tests := []struct {
		name    string
		offset  int64
		data    []byte
		want    []byte
		wantN   int
		wantErr bool
	}{
		{"write at start", 0, []byte{0xff}, []byte{0xff, 0x00, 0x00}, 1, false},
		{"write at offset", 1, []byte{0xee}, []byte{0x00, 0xee, 0x00}, 1, false},
		{"write beyond size", 3, []byte{0xdd}, nil, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bitmap := &BitmapRegion{0x00, 0x00, 0x00}

			gotN, err := bitmap.WriteAt(tt.data, tt.offset)
			if (err != nil) != tt.wantErr {
				t.Errorf("WriteAt() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if gotN != tt.wantN {
				t.Errorf("WriteAt() gotN = %v, want %v", gotN, tt.wantN)
			}
			if tt.want != nil && string(*bitmap) != string(tt.want) {
				t.Errorf("WriteAt() got = %v, want %v", *bitmap, tt.want)
			}
		})
	}
}

func TestBitmapRegion_Get(t *testing.T) {
	tests := []struct {
		name    string
		i       uint64
		want    bool
		wantErr bool
	}{
		{"bit 0 - set", 0, true, false},
		{"bit 1 - clear", 1, false, false},
		{"bit 7 - clear", 7, false, false},
		{"out of bounds", 8, false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bitmap := &BitmapRegion{0x55} // In binary: 01010101

			got, err := bitmap.Get(tt.i)
			if (err != nil) != tt.wantErr {
				t.Errorf("Get() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if got != tt.want {
				t.Errorf("Get() got = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestBitmapRegion_Set(t *testing.T) {
	tests := []struct {
		name    string
		i       uint64
		value   bool
		want    []byte
		wantErr bool
	}{
		{"set false", 0, false, []byte{0x00}, false},
		{"set true", 1, true, []byte{0x02}, false},
		{"out of bounds", 8, true, []byte{0x00}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bitmap := &BitmapRegion{0x00}

			err := bitmap.Set(tt.i, tt.value)
			if (err != nil) != tt.wantErr {
				t.Errorf("Set() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !tt.wantErr && string(*bitmap) != string(tt.want) {
				t.Errorf("Set() got = %v, want %v", *bitmap, tt.want)
			}
		})
	}
}

func TestBitmapRegion_SetAll(t *testing.T) {
	tests := []struct {
		name  string
		value bool
		want  []byte
	}{
		{"set all to false", false, []byte{0x00, 0x00}},
		{"set all to true", true, []byte{0xff, 0xff}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bitmap := &BitmapRegion{0x00, 0x00}

			err := bitmap.SetAll(tt.value)
			if err != nil {
				t.Errorf("SetAll() error = %v", err)
			}
			if string(*bitmap) != string(tt.want) {
				t.Errorf("SetAll() got = %v, want %v", *bitmap, tt.want)
			}
		})
	}
}

func TestBitmapRegion_SetRange(t *testing.T) {
	bitmap := NewBitmap(32) // 4 bytes = 32 bits

	// Set a range spanning partial start byte, full middle byte, and partial end byte: [3, 21)
	if err := bitmap.SetRange(3, 21, true); err != nil {
		t.Fatalf("SetRange(3, 21, true): %v", err)
	}
	for i := uint64(0); i < 32; i++ {
		got, err := bitmap.Get(i)
		if err != nil {
			t.Fatalf("Get(%d): %v", i, err)
		}
		want := i >= 3 && i < 21
		if got != want {
			t.Fatalf("after set [3,21): bit %d = %v, want %v", i, got, want)
		}
	}

	// Clear a subrange inside a single byte [10, 14) without disturbing neighbors.
	if err := bitmap.SetRange(10, 14, false); err != nil {
		t.Fatalf("SetRange(10, 14, false): %v", err)
	}
	for i := uint64(0); i < 32; i++ {
		got, err := bitmap.Get(i)
		if err != nil {
			t.Fatalf("Get(%d): %v", i, err)
		}
		want := (i >= 3 && i < 10) || (i >= 14 && i < 21)
		if got != want {
			t.Fatalf("after clear [10,14): bit %d = %v, want %v", i, got, want)
		}
	}

	// End past maxBits is clamped; start >= maxBits returns io.EOF.
	if err := bitmap.SetRange(28, 100, true); err != nil {
		t.Fatalf("SetRange clamped end: %v", err)
	}
	for i := uint64(28); i < 32; i++ {
		if got, _ := bitmap.Get(i); !got {
			t.Fatalf("clamped range missed bit %d", i)
		}
	}
	if err := bitmap.SetRange(32, 33, true); err != io.EOF {
		t.Fatalf("SetRange out of bounds err = %v, want io.EOF", err)
	}
}

func TestBitmapRegion_FindFirstClearAndSet(t *testing.T) {
	bitmap := NewBitmap(24) // 3 bytes = 24 bits
	if err := bitmap.SetRange(0, 13, true); err != nil {
		t.Fatalf("SetRange: %v", err)
	}
	if err := bitmap.Set(18, true); err != nil {
		t.Fatalf("Set(18): %v", err)
	}

	// First clear starting from partial byte should cross the full 0xff byte to bit 13.
	if idx, ok := bitmap.FindFirstClear(3, 24); !ok || idx != 13 {
		t.Fatalf("FindFirstClear(3, 24) = (%d, %v), want (13, true)", idx, ok)
	}
	// Bounded range [3, 13) has no clear bits.
	if idx, ok := bitmap.FindFirstClear(3, 13); ok {
		t.Fatalf("FindFirstClear(3, 13) = (%d, %v), want (_, false)", idx, ok)
	}
	// First set starting in the clear gap [13, 24) should find bit 18.
	if idx, ok := bitmap.FindFirstSet(13, 24); !ok || idx != 18 {
		t.Fatalf("FindFirstSet(13, 24) = (%d, %v), want (18, true)", idx, ok)
	}
	// Exclusive end bound [13, 18) excludes bit 18.
	if idx, ok := bitmap.FindFirstSet(13, 18); ok {
		t.Fatalf("FindFirstSet(13, 18) = (%d, %v), want (_, false)", idx, ok)
	}
}
