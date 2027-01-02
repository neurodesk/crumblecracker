package vm

import (
	"fmt"
	"io"
	"testing"
)

func TestRegionArrayReadAt(t *testing.T) {
	tests := []struct {
		name   string
		offset int64
		length int
		want   string
		err    error
	}{
		{"basic", 0, 11, "Hello World", nil},
		{"partial read", 4, 5, "o Wor", nil},
		{"midway read", 6, 5, "World", nil},
		{"final character", 11, 1, "!", nil},
		{"full read", 0, 12, "Hello World!", nil},
		{"error", -1, 0, "", fmt.Errorf("off < 0")},
		{"EOF", 12, 0, "", io.EOF},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockData := [][]byte{
				[]byte("Hello "),
				[]byte("World"),
				[]byte("!"),
			}

			regions := NewRegionArray[RawRegion]()
			for _, d := range mockData {
				regions.Append(RawRegion(d))
			}

			b := make([]byte, tt.length)
			n, err := regions.ReadAt(b, tt.offset)
			if (err != nil) != (tt.err != nil) || (err != nil && err.Error() != tt.err.Error()) {
				t.Errorf("ReadAt(%d, %d): unexpected error: got %v, want %v", tt.offset, tt.length, err, tt.err)
			}

			if tt.err == nil && n != tt.length {
				t.Errorf("ReadAt(%d, %d): unexpected read length: got %d, want %d", tt.offset, tt.length, n, tt.length)
			}

			got := string(b[:n])
			if got != tt.want {
				t.Errorf("ReadAt(%d, %d): unexpected data: got %s, want %s", tt.offset, tt.length, got, tt.want)
			}
		})
	}
}

func TestRegionArrayWriteAt(t *testing.T) {
	tests := []struct {
		name   string
		offset int64
		data   string
		want   []string // Expected data in each region after write
		err    error
	}{
		{"Basic Test", 0, "Hello World!", []string{"Hello ", "World", "!"}, nil},
		{"Writing starting from the second region", 6, "World!", []string{"\x00\x00\x00\x00\x00\x00", "World", "!"}, nil},
		{"Overwriting partial data", 0, "Hi", []string{"Hi\x00\x00\x00\x00", "\x00\x00\x00\x00\x00", "\x00"}, nil},
		{"Offset Less than zero", -1, "", []string{"\x00\x00\x00\x00\x00\x00", "\x00\x00\x00\x00\x00", "\x00"}, fmt.Errorf("off < 0")},
		{"Trying to write past end", 12, "A", []string{"\x00\x00\x00\x00\x00\x00", "\x00\x00\x00\x00\x00", "\x00"}, io.EOF},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockData := [][]byte{
				make([]byte, 6), // Placeholder for "Hello "
				make([]byte, 5), // Placeholder for "World"
				make([]byte, 1), // Placeholder for "!"
			}

			regions := NewRegionArray[RawRegion]()
			for _, d := range mockData {
				regions.Append(RawRegion(d))
			}

			n, err := regions.WriteAt([]byte(tt.data), tt.offset)
			if (err != nil) != (tt.err != nil) || (err != nil && err.Error() != tt.err.Error()) {
				t.Errorf("WriteAt(`%s`, %d): unexpected error: got %v, want %v", tt.data, tt.offset, err, tt.err)
			}
			if err == nil && n != len(tt.data) {
				t.Errorf("WriteAt(`%s`, %d): unexpected write length: got %d, want %d", tt.data, tt.offset, n, len(tt.data))
			}

			for i, wantData := range tt.want {
				if got := string(regions.Get(i)); got != wantData {
					t.Errorf("Region %d: got `%s`, want `%s` after WriteAt(`%s`, %d)", i, got, wantData, tt.data, tt.offset)
				}
			}
		})
	}
}

func TestRegionArrayCacheInvalidationOnAppendAndSet(t *testing.T) {
	regions := NewRegionArray(RawRegion([]byte("aaaa")), RawRegion([]byte("bbbb")))

	// Populate the cumulative-offset cache.
	if got := regions.Size(); got != 8 {
		t.Fatalf("initial Size() = %d, want 8", got)
	}

	// Append must invalidate cached offsets so reads reach the new tail.
	regions.Append(RawRegion([]byte("cccc")))
	if got := regions.Size(); got != 12 {
		t.Fatalf("Size() after Append = %d, want 12", got)
	}
	buf := make([]byte, 6)
	if _, err := regions.ReadAt(buf, 6); err != nil {
		t.Fatalf("ReadAt after Append: %v", err)
	}
	if string(buf) != "bbcccc" {
		t.Fatalf("ReadAt after Append = %q, want %q", string(buf), "bbcccc")
	}

	// Set with a different-sized region must shift subsequent cumulative offsets.
	regions.Set(0, RawRegion([]byte("XX")))
	if got := regions.Size(); got != 10 {
		t.Fatalf("Size() after Set = %d, want 10", got)
	}
	full := make([]byte, 10)
	if _, err := regions.ReadAt(full, 0); err != nil {
		t.Fatalf("ReadAt after Set: %v", err)
	}
	if string(full) != "XXbbbbcccc" {
		t.Fatalf("ReadAt after Set = %q, want %q", string(full), "XXbbbbcccc")
	}
}
