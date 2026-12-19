package desktopapp

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/tinyrange/crumblecracker/internal/display"
	client "github.com/tinyrange/crumblecracker/internal/protocol"
)

const (
	glassStreamProtocol    = "ndappx-glass-v1"
	glassStreamMagic       = "NDGL"
	glassStreamVersion     = 1
	glassStreamMaxPayload  = 64 * 1024 * 1024
	glassStreamMinDim      = 64
	glassStreamMaxDim      = 8192
	glassStreamSyncTick    = 200 * time.Millisecond
	glassStreamHeaderBytes = 12

	glassMsgFramebufferUpdate byte = 0x01
	glassMsgCursorUpdate      byte = 0x02
	glassMsgGuestClipboard    byte = 0x03

	glassMsgKey          byte = 0x81
	glassMsgPointer      byte = 0x82
	glassMsgScroll       byte = 0x83
	glassMsgResize       byte = 0x84
	glassMsgSetClipboard byte = 0x85
)

type headlessGlassStreamer interface {
	StartGlassSession(ctx context.Context, id string) (display.Session, error)
}

func (d *headlessRuntimeDriver) StartGlassSession(ctx context.Context, id string) (display.Session, error) {
	api := d.machine(id)
	if api == nil {
		return nil, headlessFailure("invalid_state", "VM is unavailable")
	}
	response, err := api.RunInContext(ctx, id, client.RunRequest{
		Command: []string{"systemctl", "start", "neurodesktop-glass.service"},
		User:    "root",
	})
	if err != nil {
		return nil, err
	}
	if response.ExitCode != 0 {
		return nil, headlessFailure("desktop_start_failed", "Guest desktop service could not start")
	}
	if err := waitForDesktop(ctx, api, id); err != nil {
		return nil, err
	}
	session, ok := api.DisplaySession(id)
	if !ok || session == nil {
		return nil, headlessFailure("display_unavailable", "VM display session is unavailable")
	}
	return session, nil
}

func (s *headlessServer) glassStreamSupported() bool {
	_, ok := s.driver.(headlessGlassStreamer)
	return ok
}

func headerContainsToken(header http.Header, key, token string) bool {
	for _, value := range header.Values(key) {
		for _, part := range strings.Split(value, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}

func (s *headlessServer) handleGlassStream(w http.ResponseWriter, r *http.Request) {
	if !strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), glassStreamProtocol) ||
		!headerContainsToken(r.Header, "Connection", "upgrade") {
		w.Header().Set("Upgrade", glassStreamProtocol)
		headlessHTTPError(w, 426, "upgrade_required", "Upgrade to ndappx-glass-v1 is required")
		return
	}
	streamer, ok := s.driver.(headlessGlassStreamer)
	if !ok {
		headlessHTTPError(w, 501, "unsupported_configuration", "Embedded Glass stream is unavailable")
		return
	}
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		headlessHTTPError(w, 500, "internal_error", "Connection hijacking is unavailable")
		return
	}

	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	vmID := parts[2]

	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		headlessHTTPError(w, 503, "shutting_down", "Backend is shutting down")
		return
	}
	vm := s.vms[vmID]
	if vm == nil {
		s.mu.Unlock()
		headlessHTTPError(w, 404, "not_found", "VM not found")
		return
	}
	if vm.State != "running" || vm.Active != nil {
		s.mu.Unlock()
		headlessHTTPError(w, 409, "invalid_state", "VM is not ready for a Glass stream")
		return
	}
	if vm.Glass != nil && (vm.Glass.State == "starting" || vm.Glass.State == "open") {
		s.mu.Unlock()
		headlessHTTPError(w, 409, "resource_in_use", "A Glass session is already open for this VM")
		return
	}
	streamCtx, streamCancel := context.WithCancel(s.ctx)
	done := make(chan struct{})
	vm.Glass = &headlessGlass{
		ID:    headlessID("glass_"),
		State: "starting",
		Title: "Embedded Glass",
	}
	vm.cancel = streamCancel
	vm.done = done
	s.jobs.Add(1)
	s.mu.Unlock()

	release := func(failedErr error) {
		s.mu.Lock()
		if vm.Glass != nil {
			if failedErr != nil {
				vm.Glass.State = "failed"
				vm.LastError = asHeadlessError(failedErr, "display_failed")
			} else {
				vm.Glass.State = "closed"
			}
		}
		if vm.done == done {
			vm.cancel = nil
			vm.done = nil
		}
		s.mu.Unlock()
		streamCancel()
		close(done)
		s.jobs.Done()
	}

	startCtx, startCancel := context.WithTimeout(streamCtx, 60*time.Second)
	session, err := streamer.StartGlassSession(startCtx, vmID)
	startCancel()
	if err != nil {
		release(err)
		e := asHeadlessError(err, "display_failed")
		headlessJSON(w, headlessErrorStatus(e), map[string]any{"error": e})
		return
	}

	width, height := session.Size()
	s.mu.Lock()
	vm.Glass.State = "open"
	vm.Glass.Width = width
	vm.Glass.Height = height
	s.mu.Unlock()
	s.config.log.event("glass_stream_opened", "vm_id", vmID, "width", width, "height", height)

	conn, rw, err := hijacker.Hijack()
	if err != nil {
		release(err)
		return
	}
	// Clear http.Server ReadTimeout/WriteTimeout deadlines inherited across Hijack
	// so long-lived Glass streams do not time out after ReadTimeout (or immediately
	// if StartGlassSession took longer than ReadTimeout).
	_ = conn.SetDeadline(time.Time{})

	defer func() {
		_ = conn.Close()
		s.config.log.event("glass_stream_closed", "vm_id", vmID)
		release(nil)
	}()

	upgradeResp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: " + glassStreamProtocol + "\r\n" +
		"Connection: Upgrade\r\n\r\n"
	if _, err := rw.WriteString(upgradeResp); err != nil {
		return
	}
	if err := rw.Flush(); err != nil {
		return
	}

	serveGlassStream(streamCtx, conn, rw.Reader, session)
}

func serveGlassStream(ctx context.Context, conn net.Conn, reader *bufio.Reader, session display.Session) {
	sessionCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Unblock reads promptly when stop/shutdown cancels the stream context.
	go func() {
		<-sessionCtx.Done()
		_ = conn.SetDeadline(time.Now())
		_ = conn.Close()
	}()

	var writeMu sync.Mutex
	sendPacket := func(msgType byte, payload []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return writeGlassPacket(conn, msgType, payload)
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer cancel()
		streamGlassOutputs(sessionCtx, session, sendPacket)
	}()

	for {
		msgType, payload, err := readGlassPacket(reader)
		if err != nil {
			cancel()
			break
		}
		if err := dispatchGlassInput(session, msgType, payload); err != nil {
			cancel()
			break
		}
	}

	wg.Wait()
}

func streamGlassOutputs(
	ctx context.Context,
	session display.Session,
	send func(byte, []byte) error,
) {
	var lastFrameGen uint64
	var lastCursorPosGen uint64
	var lastCursorImgGen uint64
	var lastClipGen uint64

	sendSnapshot := func(incremental bool) error {
		w, h := session.Size()
		if w < 1 || h < 1 {
			return nil
		}
		update := session.Snapshot(image.Rect(0, 0, w, h), lastFrameGen, incremental)
		if update.Width < 1 || update.Height < 1 || update.Rect.Empty() {
			return nil
		}
		if incremental && update.Generation == lastFrameGen {
			return nil
		}
		if len(update.Pixels) != update.Rect.Dx()*update.Rect.Dy()*4 {
			return nil
		}
		payload := encodeFramebufferUpdate(update)
		if err := send(glassMsgFramebufferUpdate, payload); err != nil {
			return err
		}
		lastFrameGen = update.Generation
		return nil
	}

	sendAuxiliary := func() error {
		if cp, ok := session.(display.CursorProvider); ok {
			cur := cp.Cursor()
			if cur.PositionGeneration != lastCursorPosGen || cur.Generation != lastCursorImgGen {
				if err := send(glassMsgCursorUpdate, encodeCursorUpdate(cur)); err != nil {
					return err
				}
				lastCursorPosGen = cur.PositionGeneration
				lastCursorImgGen = cur.Generation
			}
		}
		if text, gen := session.GuestClipboard(); gen != lastClipGen {
			if err := send(glassMsgGuestClipboard, encodeGuestClipboard(gen, text)); err != nil {
				return err
			}
			lastClipGen = gen
		}
		return nil
	}

	// Send initial full framebuffer + cursor/clipboard snapshot immediately.
	if err := sendSnapshot(false); err != nil {
		return
	}
	if err := sendAuxiliary(); err != nil {
		return
	}

	changed := session.Changed()
	ticker := time.NewTicker(glassStreamSyncTick)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-changed:
			if !ok {
				return
			}
			if err := sendSnapshot(true); err != nil {
				return
			}
			if err := sendAuxiliary(); err != nil {
				return
			}
		case <-ticker.C:
			if err := sendAuxiliary(); err != nil {
				return
			}
		}
	}
}

func dispatchGlassInput(session display.Session, msgType byte, payload []byte) error {
	switch msgType {
	case glassMsgKey:
		if len(payload) != 3 {
			return errors.New("invalid key payload length")
		}
		code := binary.LittleEndian.Uint16(payload[0:2])
		down := payload[2] != 0
		return session.Key(code, down)
	case glassMsgPointer:
		if len(payload) != 10 {
			return errors.New("invalid pointer payload length")
		}
		x := binary.LittleEndian.Uint32(payload[0:4])
		y := binary.LittleEndian.Uint32(payload[4:8])
		buttons := payload[8]
		prevButtons := payload[9]
		return session.Pointer(x, y, buttons, prevButtons)
	case glassMsgScroll:
		if len(payload) != 8 {
			return errors.New("invalid scroll payload length")
		}
		dx := int32(binary.LittleEndian.Uint32(payload[0:4]))
		dy := int32(binary.LittleEndian.Uint32(payload[4:8]))
		if scroller, ok := session.(display.HighResolutionScroller); ok {
			return scroller.Scroll(dx, dy)
		}
		return nil
	case glassMsgResize:
		if len(payload) != 8 {
			return errors.New("invalid resize payload length")
		}
		w := int(binary.LittleEndian.Uint32(payload[0:4]))
		h := int(binary.LittleEndian.Uint32(payload[4:8]))
		if w < glassStreamMinDim || w > glassStreamMaxDim || h < glassStreamMinDim || h > glassStreamMaxDim {
			return fmt.Errorf("resize dimensions out of bounds: %dx%d", w, h)
		}
		return session.Resize(w, h)
	case glassMsgSetClipboard:
		session.SetClipboard(string(payload))
		return nil
	default:
		return fmt.Errorf("unknown glass input message type 0x%02x", msgType)
	}
}

func writeGlassPacket(w io.Writer, msgType byte, payload []byte) error {
	if len(payload) > glassStreamMaxPayload {
		return fmt.Errorf("glass payload exceeds %d bytes", glassStreamMaxPayload)
	}
	var hdr [glassStreamHeaderBytes]byte
	copy(hdr[0:4], glassStreamMagic)
	hdr[4] = glassStreamVersion
	hdr[5] = msgType
	binary.LittleEndian.PutUint16(hdr[6:8], 0)
	binary.LittleEndian.PutUint32(hdr[8:12], uint32(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := w.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

func readGlassPacket(r io.Reader) (byte, []byte, error) {
	var hdr [glassStreamHeaderBytes]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	if string(hdr[0:4]) != glassStreamMagic {
		return 0, nil, errors.New("invalid glass packet magic")
	}
	if hdr[4] != glassStreamVersion {
		return 0, nil, fmt.Errorf("unsupported glass protocol version %d", hdr[4])
	}
	payloadLen := int(binary.LittleEndian.Uint32(hdr[8:12]))
	if payloadLen < 0 || payloadLen > glassStreamMaxPayload {
		return 0, nil, fmt.Errorf("glass payload too large: %d", payloadLen)
	}
	payload := make([]byte, payloadLen)
	if payloadLen > 0 {
		if _, err := io.ReadFull(r, payload); err != nil {
			return 0, nil, err
		}
	}
	return hdr[5], payload, nil
}

func encodeFramebufferUpdate(f display.FramebufferUpdate) []byte {
	buf := make([]byte, 32+len(f.Pixels))
	binary.LittleEndian.PutUint32(buf[0:4], uint32(f.Width))
	binary.LittleEndian.PutUint32(buf[4:8], uint32(f.Height))
	binary.LittleEndian.PutUint64(buf[8:16], f.Generation)
	binary.LittleEndian.PutUint32(buf[16:20], uint32(f.Rect.Min.X))
	binary.LittleEndian.PutUint32(buf[20:24], uint32(f.Rect.Min.Y))
	binary.LittleEndian.PutUint32(buf[24:28], uint32(f.Rect.Dx()))
	binary.LittleEndian.PutUint32(buf[28:32], uint32(f.Rect.Dy()))
	copy(buf[32:], f.Pixels)
	return buf
}

func encodeCursorUpdate(c display.CursorUpdate) []byte {
	buf := make([]byte, 41+len(c.Pixels))
	binary.LittleEndian.PutUint32(buf[0:4], uint32(int32(c.X)))
	binary.LittleEndian.PutUint32(buf[4:8], uint32(int32(c.Y)))
	binary.LittleEndian.PutUint32(buf[8:12], uint32(c.Width))
	binary.LittleEndian.PutUint32(buf[12:16], uint32(c.Height))
	binary.LittleEndian.PutUint32(buf[16:20], uint32(int32(c.HotX)))
	binary.LittleEndian.PutUint32(buf[20:24], uint32(int32(c.HotY)))
	if c.Visible {
		buf[24] = 1
	}
	binary.LittleEndian.PutUint64(buf[25:33], c.PositionGeneration)
	binary.LittleEndian.PutUint64(buf[33:41], c.Generation)
	copy(buf[41:], c.Pixels)
	return buf
}

func encodeGuestClipboard(generation uint64, text string) []byte {
	buf := make([]byte, 8+len(text))
	binary.LittleEndian.PutUint64(buf[0:8], generation)
	copy(buf[8:], text)
	return buf
}
