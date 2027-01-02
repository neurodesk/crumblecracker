package guestinit

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"sync"
)

var (
	embeddedCompressedPayloads = map[string][]byte{}

	payloadCacheMu sync.Mutex
	payloadCache   = map[string][]byte{}
)

func embeddedCompressedPayload(goarch string) []byte {
	return embeddedCompressedPayloads[goarch]
}

func loadEmbeddedPayload(goarch string) ([]byte, error) {
	payloadCacheMu.Lock()
	if cached, ok := payloadCache[goarch]; ok {
		payloadCacheMu.Unlock()
		return cached, nil
	}
	payloadCacheMu.Unlock()

	compressed := embeddedCompressedPayload(goarch)
	if len(compressed) == 0 {
		return nil, fmt.Errorf("guest init payload for %q is empty", goarch)
	}
	gr, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, fmt.Errorf("open compressed guest init payload for %q: %w", goarch, err)
	}
	defer gr.Close()
	payload, err := io.ReadAll(gr)
	if err != nil {
		return nil, fmt.Errorf("decompress guest init payload for %q: %w", goarch, err)
	}
	if err := validateGuestInitPayload(goarch, payload); err != nil {
		return nil, err
	}

	payloadCacheMu.Lock()
	if existing, ok := payloadCache[goarch]; ok {
		payloadCacheMu.Unlock()
		return existing, nil
	}
	payloadCache[goarch] = payload
	payloadCacheMu.Unlock()
	return payload, nil
}
