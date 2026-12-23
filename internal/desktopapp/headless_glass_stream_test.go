package desktopapp

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tinyrange/crumblecracker/internal/display"
)

type fakeDisplaySession struct {
	mu          sync.Mutex
	width       int
	height      int
	generation  uint64
	rect        image.Rectangle
	pixels      []byte
	changed     chan struct{}
	cursor      display.CursorUpdate
	guestClip   string
	guestGen    uint64
	hostClip    string
	keys        []struct{ code uint16; down bool }
	pointers    []struct{ x, y uint32; b, pb uint8 }
	scrolls     []struct{ dx, dy int32 }
	resizes     []struct{ w, h int }
	inputSignal chan struct{}
}

func newFakeDisplaySession(w, h int) *fakeDisplaySession {
	px := make([]byte, w*h*4)
	for i := 0; i < len(px); i += 4 {
		px[i], px[i+1], px[i+2], px[i+3] = 10, 20, 30, 0
	}
	return &fakeDisplaySession{
		width:       w,
		height:      h,
		generation:  1,
		rect:        image.Rect(0, 0, w, h),
		pixels:      px,
		changed:     make(chan struct{}, 8),
		cursor:      display.CursorUpdate{X: 12, Y: 34, Width: 1, Height: 1, HotX: 0, HotY: 0, Visible: true, PositionGeneration: 1, Generation: 1, Pixels: []byte{1, 2, 3, 255}},
		guestClip:   "hello from guest",
		guestGen:    1,
		inputSignal: make(chan struct{}, 16),
	}
}

func (f *fakeDisplaySession) Size() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.width, f.height
}

func (f *fakeDisplaySession) Snapshot(req image.Rectangle, since uint64, incremental bool) display.FramebufferUpdate {
	f.mu.Lock()
	defer f.mu.Unlock()
	if incremental && since == f.generation {
		return display.FramebufferUpdate{Width: f.width, Height: f.height, Generation: f.generation}
	}
	return display.FramebufferUpdate{
		Width:      f.width,
		Height:     f.height,
		Generation: f.generation,
		Rect:       f.rect,
		Pixels:     append([]byte(nil), f.pixels...),
	}
}

func (f *fakeDisplaySession) Changed() <-chan struct{} { return f.changed }
func (f *fakeDisplaySession) Resize(w, h int) error {
	f.mu.Lock()
	f.width, f.height = w, h
	f.resizes = append(f.resizes, struct{ w, h int }{w, h})
	f.mu.Unlock()
	f.signalInput()
	return nil
}
func (f *fakeDisplaySession) Key(code uint16, down bool) error {
	f.mu.Lock()
	f.keys = append(f.keys, struct{ code uint16; down bool }{code, down})
	f.mu.Unlock()
	f.signalInput()
	return nil
}
func (f *fakeDisplaySession) Pointer(x, y uint32, b, pb uint8) error {
	f.mu.Lock()
	f.pointers = append(f.pointers, struct{ x, y uint32; b, pb uint8 }{x, y, b, pb})
	f.mu.Unlock()
	f.signalInput()
	return nil
}
func (f *fakeDisplaySession) Scroll(dx, dy int32) error {
	f.mu.Lock()
	f.scrolls = append(f.scrolls, struct{ dx, dy int32 }{dx, dy})
	f.mu.Unlock()
	f.signalInput()
	return nil
}
func (f *fakeDisplaySession) SetClipboard(text string) {
	f.mu.Lock()
	f.hostClip = text
	f.mu.Unlock()
	f.signalInput()
}
func (f *fakeDisplaySession) GuestClipboard() (string, uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.guestClip, f.guestGen
}
func (f *fakeDisplaySession) Cursor() display.CursorUpdate {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cursor
}
func (f *fakeDisplaySession) signalInput() {
	select {
	case f.inputSignal <- struct{}{}:
	default:
	}
}

type headlessFakeStreamer struct {
	*headlessFake
	session *fakeDisplaySession
}

func (f *headlessFakeStreamer) StartGlassSession(context.Context, string) (display.Session, error) {
	return f.session, nil
}

func startLoopbackStreamServer(t *testing.T, session *fakeDisplaySession) (*headlessServer, string, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host := ln.Addr().String()
	token := "stream-secret-token"
	config, err := normalizeConfig(Config{ProductName: "test", Kind: "ndappx", DefaultImage: "example.org/image:tag", DefaultMemoryMB: 256, DefaultCPUs: 1})
	if err != nil {
		t.Fatal(err)
	}
	driver := &headlessFakeStreamer{
		headlessFake: &headlessFake{closeGlass: make(chan struct{}, 1), focusedGlass: make(chan struct{}, 1)},
		session:      session,
	}
	srv := newHeadlessServer(config, t.TempDir(), host, token, driver)
	srv.vms["vm_stream"] = &headlessVM{ID: "vm_stream", State: "running", ownsResources: true}
	httpSrv := &http.Server{Handler: srv}
	go func() { _ = httpSrv.Serve(ln) }()
	t.Cleanup(func() {
		_ = httpSrv.Close()
		_ = ln.Close()
	})
	return srv, host, token
}

func dialGlassStream(t *testing.T, host, token, vmID string) (net.Conn, *bufio.Reader, string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", host, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	req := fmt.Sprintf("POST /v1/vms/%s/glass/stream HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer %s\r\nConnection: Upgrade\r\nUpgrade: %s\r\n\r\n", vmID, host, token, glassStreamProtocol)
	if _, err := io.WriteString(conn, req); err != nil {
		_ = conn.Close()
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	statusLine, err := reader.ReadString('\n')
	if err != nil {
		_ = conn.Close()
		t.Fatal(err)
	}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			_ = conn.Close()
			t.Fatal(err)
		}
		if strings.TrimSpace(line) == "" {
			break
		}
	}
	return conn, reader, strings.TrimSpace(statusLine)
}

func TestHeadlessGlassStreamProtocolAndLifecycle(t *testing.T) {
	session := newFakeDisplaySession(4, 2)
	srv, host, token := startLoopbackStreamServer(t, session)

	// 1. /v1/info advertises glass_stream capability.
	req, _ := http.NewRequest("GET", "http://"+host+"/v1/info", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var info struct {
		Capabilities map[string]any `json:"capabilities"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&info)
	_ = resp.Body.Close()
	if info.Capabilities["glass_stream"] != true {
		t.Fatalf("expected glass_stream capability true, got %#v", info.Capabilities)
	}

	// 2. Missing Upgrade header returns 426.
	reqNoUpgrade, _ := http.NewRequest("POST", "http://"+host+"/v1/vms/vm_stream/glass/stream", nil)
	reqNoUpgrade.Header.Set("Authorization", "Bearer "+token)
	resp426, err := http.DefaultClient.Do(reqNoUpgrade)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp426.Body.Close()
	if resp426.StatusCode != 426 {
		t.Fatalf("expected 426 without Upgrade header, got %d", resp426.StatusCode)
	}

	// 3. Upgrade succeeds and streams initial frame, cursor, and clipboard.
	conn, reader, status := dialGlassStream(t, host, token, "vm_stream")
	if !strings.Contains(status, "101 Switching Protocols") {
		t.Fatalf("expected 101, got %q", status)
	}

	// Second concurrent stream must be rejected with 409.
	conn2, _, status2 := dialGlassStream(t, host, token, "vm_stream")
	_ = conn2.Close()
	if !strings.Contains(status2, "409") {
		t.Fatalf("expected 409 for concurrent stream, got %q", status2)
	}

	gotFrame, gotCursor, gotClip := false, false, false
	for !(gotFrame && gotCursor && gotClip) {
		msgType, payload, err := readGlassPacket(reader)
		if err != nil {
			t.Fatal(err)
		}
		switch msgType {
		case glassMsgFramebufferUpdate:
			w := binary.LittleEndian.Uint32(payload[0:4])
			h := binary.LittleEndian.Uint32(payload[4:8])
			gen := binary.LittleEndian.Uint64(payload[8:16])
			if w != 4 || h != 2 || gen != 1 || len(payload) != 32+4*2*4 {
				t.Fatalf("unexpected initial frame header: %dx%d gen=%d len=%d", w, h, gen, len(payload))
			}
			gotFrame = true
		case glassMsgCursorUpdate:
			if len(payload) != 41+4 || payload[24] != 1 {
				t.Fatalf("unexpected cursor update len=%d", len(payload))
			}
			gotCursor = true
		case glassMsgGuestClipboard:
			if string(payload[8:]) != "hello from guest" {
				t.Fatalf("unexpected guest clipboard %q", string(payload[8:]))
			}
			gotClip = true
		}
	}

	// 4. Trigger dirty-rect update and confirm incremental delivery.
	session.mu.Lock()
	session.generation = 2
	session.rect = image.Rect(1, 0, 3, 1)
	session.pixels = []byte{99, 88, 77, 0, 66, 55, 44, 0}
	session.mu.Unlock()
	session.changed <- struct{}{}

	msgType, payload, err := readGlassPacket(reader)
	if err != nil {
		t.Fatal(err)
	}
	if msgType != glassMsgFramebufferUpdate || binary.LittleEndian.Uint64(payload[8:16]) != 2 || binary.LittleEndian.Uint32(payload[24:28]) != 2 {
		t.Fatalf("unexpected incremental frame msg=0x%02x len=%d", msgType, len(payload))
	}

	// 5. Send Key, Pointer, Scroll, Resize, and SetClipboard from client -> server.
	keyBuf := []byte{30, 0, 1}
	if err := writeGlassPacket(conn, glassMsgKey, keyBuf); err != nil {
		t.Fatal(err)
	}
	ptrBuf := make([]byte, 10)
	binary.LittleEndian.PutUint32(ptrBuf[0:4], 100)
	binary.LittleEndian.PutUint32(ptrBuf[4:8], 200)
	ptrBuf[8], ptrBuf[9] = 1, 0
	if err := writeGlassPacket(conn, glassMsgPointer, ptrBuf); err != nil {
		t.Fatal(err)
	}
	scrollBuf := make([]byte, 8)
	dx, dy := int32(0), int32(-120)
	binary.LittleEndian.PutUint32(scrollBuf[0:4], uint32(dx))
	binary.LittleEndian.PutUint32(scrollBuf[4:8], uint32(dy))
	if err := writeGlassPacket(conn, glassMsgScroll, scrollBuf); err != nil {
		t.Fatal(err)
	}
	resizeBuf := make([]byte, 8)
	binary.LittleEndian.PutUint32(resizeBuf[0:4], 1280)
	binary.LittleEndian.PutUint32(resizeBuf[4:8], 720)
	if err := writeGlassPacket(conn, glassMsgResize, resizeBuf); err != nil {
		t.Fatal(err)
	}
	if err := writeGlassPacket(conn, glassMsgSetClipboard, []byte("from rune host")); err != nil {
		t.Fatal(err)
	}

	for range 5 {
		select {
		case <-session.inputSignal:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for input delivery")
		}
	}

	session.mu.Lock()
	if len(session.keys) != 1 || session.keys[0].code != 30 || !session.keys[0].down {
		t.Fatalf("unexpected keys: %+v", session.keys)
	}
	if len(session.pointers) != 1 || session.pointers[0].x != 100 || session.pointers[0].y != 200 {
		t.Fatalf("unexpected pointers: %+v", session.pointers)
	}
	if len(session.scrolls) != 1 || session.scrolls[0].dy != -120 {
		t.Fatalf("unexpected scrolls: %+v", session.scrolls)
	}
	if len(session.resizes) != 1 || session.resizes[0].w != 1280 || session.resizes[0].h != 720 {
		t.Fatalf("unexpected resizes: %+v", session.resizes)
	}
	if session.hostClip != "from rune host" {
		t.Fatalf("unexpected host clipboard: %q", session.hostClip)
	}
	session.mu.Unlock()

	// 6. Disconnecting detaches Glass while leaving VM running, and reconnect works.
	_ = conn.Close()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		srv.mu.Lock()
		state := srv.vms["vm_stream"].Glass.State
		vmState := srv.vms["vm_stream"].State
		srv.mu.Unlock()
		if state == "closed" && vmState == "running" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	srv.mu.Lock()
	if srv.vms["vm_stream"].Glass.State != "closed" || srv.vms["vm_stream"].State != "running" {
		srv.mu.Unlock()
		t.Fatalf("expected closed glass + running VM after disconnect")
	}
	srv.mu.Unlock()

	// Reconnect + shutdown tears down the active stream cleanly.
	conn3, _, status3 := dialGlassStream(t, host, token, "vm_stream")
	defer conn3.Close()
	if !strings.Contains(status3, "101 Switching Protocols") {
		t.Fatalf("expected reconnect 101, got %q", status3)
	}
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer shutCancel()
	if err := srv.shutdown(shutCtx); err != nil {
		t.Fatalf("shutdown with active glass stream failed: %v", err)
	}
}

func TestHeadlessGlassStreamClearsHTTPServerDeadlines(t *testing.T) {
	session := newFakeDisplaySession(4, 2)
	cfg, err := normalizeConfig(Config{
		ProductName:       "Test",
		Kind:              "ndappx",
		DefaultVMName:     "test-vm",
		DefaultImage:      "example/neurodesktop:latest",
		DefaultMemoryMB:   1024,
		DefaultCPUs:       1,
		DefaultUser:       "jovyan",
		GuestStorageMount: "/vmsh-neurodesktop-storage",
	})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	host := ln.Addr().String()
	token := "deadline-test-token"
	driver := &headlessFakeStreamer{
		headlessFake: &headlessFake{closeGlass: make(chan struct{}, 1), focusedGlass: make(chan struct{}, 1)},
		session:      session,
	}
	srv := newHeadlessServer(cfg, t.TempDir(), host, token, driver)
	srv.vms["vm_deadline"] = &headlessVM{
		ID:            "vm_deadline",
		Name:          "test-vm",
		ImageID:       "img_test",
		State:         "running",
		ownsResources: true,
	}
	// Match runHeadless's http.Server deadlines (scaled down) to prove Hijack clears them.
	httpSrv := &http.Server{
		Handler:      srv,
		ReadTimeout:  60 * time.Millisecond,
		WriteTimeout: 60 * time.Millisecond,
	}
	go func() { _ = httpSrv.Serve(ln) }()
	t.Cleanup(func() { _ = httpSrv.Close() })

	conn, reader, status := dialGlassStream(t, host, token, "vm_deadline")
	defer conn.Close()
	if !strings.Contains(status, "101 Switching Protocols") {
		t.Fatalf("expected 101 Switching Protocols, got %q", status)
	}

	// Drain initial framebuffer, cursor, and clipboard packets.
	for range 3 {
		if _, _, err := readGlassPacket(reader); err != nil {
			t.Fatalf("initial packet read failed: %v", err)
		}
	}

	// Wait longer than ReadTimeout/WriteTimeout and verify the stream stays alive.
	time.Sleep(150 * time.Millisecond)

	if err := writeGlassPacket(conn, glassMsgKey, []byte{31, 0, 1}); err != nil {
		t.Fatalf("write after ReadTimeout failed: %v", err)
	}
	select {
	case <-session.inputSignal:
	case <-time.After(2 * time.Second):
		t.Fatal("stream closed after http.Server ReadTimeout instead of clearing deadlines")
	}

	session.mu.Lock()
	session.generation = 2
	session.pixels[0] = 99
	session.mu.Unlock()
	session.changed <- struct{}{}

	msgType, _, err := readGlassPacket(reader)
	if err != nil || msgType != glassMsgFramebufferUpdate {
		t.Fatalf("expected incremental framebuffer after WriteTimeout, got type=%d err=%v", msgType, err)
	}
}
