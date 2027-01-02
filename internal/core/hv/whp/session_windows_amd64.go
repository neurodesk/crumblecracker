//go:build windows && amd64

package whp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tinyrange/crumblecracker/internal/core/amd64vm"
	managedagent "github.com/tinyrange/crumblecracker/internal/core/managed/agent"
	managedsession "github.com/tinyrange/crumblecracker/internal/core/managed/session"
	"github.com/tinyrange/crumblecracker/internal/core/virgl"
	"github.com/tinyrange/crumblecracker/internal/core/virtio"
	"github.com/tinyrange/crumblecracker/internal/core/vmruntime"
	"github.com/tinyrange/crumblecracker/internal/protocol"
)

type sessionDone struct {
	ch   chan struct{}
	once sync.Once
	mu   sync.Mutex
	err  error
}

func newSessionDone() *sessionDone {
	return &sessionDone{ch: make(chan struct{})}
}

func (d *sessionDone) finish(err error) {
	if d == nil {
		return
	}
	d.once.Do(func() {
		d.mu.Lock()
		d.err = err
		d.mu.Unlock()
		close(d.ch)
	})
}

func (d *sessionDone) wait() error {
	if d == nil {
		return nil
	}
	<-d.ch
	return d.result()
}

func (d *sessionDone) result() error {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.err
}

func (d *sessionDone) done() <-chan struct{} {
	if d == nil {
		return nil
	}
	return d.ch
}

func sessionExitError(err error) error {
	if err != nil {
		return fmt.Errorf("managed session exited: %w", err)
	}
	return fmt.Errorf("managed session exited")
}

type ManagedSession struct {
	cancel            context.CancelFunc
	done              *sessionDone
	control           io.ReadWriteCloser
	listener          io.Closer
	clipboardListener io.Closer
	displayListener   io.Closer
	vsock             *virtio.Vsock
	desktop           *virtio.Desktop
	bootWriter        *vmruntime.BootEventWriter
	transcript        *vmruntime.SerialTranscript
	serialOut         *vmruntime.SerialTranscript
	platform          *bootPlatform
	sendMu            sync.Mutex
	nextID            atomic.Uint64
	dmesg             bool
}

type ManagedSessionOptions struct {
	SnapshotDir     string
	RestoreSnapshot string
	DisplayWidth    uint32
	DisplayHeight   uint32
	Accelerated3D   bool
}

const (
	execTerminateGrace = 500 * time.Millisecond
	execKillWait       = 2 * time.Second
)

func StartManagedSession(ctx context.Context, kernel []byte, initrd []byte, memoryMB uint64, cpus int, dmesg bool, fsdevs []*virtio.FS, onEvent func(client.BootEvent) error) (*ManagedSession, error) {
	return StartManagedSessionWithNet(ctx, kernel, initrd, memoryMB, cpus, dmesg, fsdevs, nil, onEvent)
}

func StartManagedSessionWithNet(ctx context.Context, kernel []byte, initrd []byte, memoryMB uint64, cpus int, dmesg bool, fsdevs []*virtio.FS, netdev *virtio.Net, onEvent func(client.BootEvent) error) (*ManagedSession, error) {
	return StartManagedSessionWithNetOptions(ctx, kernel, initrd, memoryMB, cpus, dmesg, fsdevs, netdev, ManagedSessionOptions{}, onEvent)
}

func StartManagedSessionWithNetOptions(ctx context.Context, kernel []byte, initrd []byte, memoryMB uint64, cpus int, dmesg bool, fsdevs []*virtio.FS, netdev *virtio.Net, opts ManagedSessionOptions, onEvent func(client.BootEvent) error) (*ManagedSession, error) {
	if cpus <= 0 {
		cpus = 1
	}
	if cpus > 1 && (strings.TrimSpace(opts.SnapshotDir) != "" || strings.TrimSpace(opts.RestoreSnapshot) != "") {
		return nil, fmt.Errorf("WHP startup snapshots currently support only one vCPU")
	}
	if (strings.TrimSpace(opts.SnapshotDir) != "" || strings.TrimSpace(opts.RestoreSnapshot) != "") &&
		(opts.DisplayWidth != 0 || opts.DisplayHeight != 0) {
		return nil, fmt.Errorf("display-enabled VMs do not support startup snapshots")
	}
	if snapshotPath := strings.TrimSpace(opts.RestoreSnapshot); snapshotPath != "" {
		return StartManagedSessionFromSnapshot(ctx, snapshotPath, memoryMB, dmesg, fsdevs, netdev, onEvent)
	}
	if err := emitManagedBootStatus(onEvent, "starting VM"); err != nil {
		return nil, err
	}
	backend := virtio.NewSimpleVsockBackend()
	listener, err := backend.Listen(vmruntime.ControlPort)
	if err != nil {
		return nil, fmt.Errorf("listen vsock control: %w", err)
	}

	vsock := virtio.NewVsock(amd64vm.VsockBase, amd64vm.VsockSize, amd64vm.VsockIRQ, vmruntime.GuestCID, backend)
	desktop, displayDevices, clipboardListener, displayListener, err := newManagedDesktop(backend, opts)
	if err != nil {
		_ = listener.Close()
		vsock.Close()
		return nil, err
	}
	connCh := make(chan virtio.VsockConn, 1)
	acceptErrCh := make(chan error, 1)
	controlTranscript := vmruntime.NewSerialTranscript()
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			acceptErrCh <- err
			return
		}
		connCh <- conn
		_, _ = io.Copy(controlTranscript, conn)
	}()

	var bootWriter *vmruntime.BootEventWriter
	var serialWriter io.Writer
	if onEvent != nil {
		bootWriter = vmruntime.NewBootEventWriter(onEvent)
		serialWriter = bootWriter
	}
	vm, platform, serialOut, err := prepareManagedVM(kernel, initrd, memoryMB, cpus, dmesg, fsdevs, vsock, netdev, displayDevices, strings.TrimSpace(opts.SnapshotDir), serialWriter)
	if err != nil {
		if desktop != nil {
			err = errors.Join(err, desktop.GPU.Close())
		}
		closeManagedDisplayListeners(clipboardListener, displayListener)
		_ = listener.Close()
		vsock.Close()
		if bootWriter != nil {
			_ = bootWriter.Close()
		}
		return nil, err
	}

	runCtx, cancel := context.WithCancel(context.Background())
	if clipboardListener != nil {
		go serveClipboardConnections(runCtx, clipboardListener, desktop.Clipboard)
	}
	if displayListener != nil {
		go serveDisplayConnections(runCtx, displayListener, desktop)
	}
	done := newSessionDone()
	go func() {
		err := runManagedExecVM(runCtx, vm, platform, serialOut)
		if desktop != nil {
			err = errors.Join(err, desktop.GPU.Close())
		}
		platform.Close()
		err = errors.Join(err, vm.Close())
		done.finish(err)
	}()

	var control virtio.VsockConn
	select {
	case err := <-acceptErrCh:
		cancel()
		closeManagedDisplayListeners(clipboardListener, displayListener)
		_ = listener.Close()
		vsock.Close()
		if bootWriter != nil {
			_ = bootWriter.Close()
		}
		return nil, transcriptError(err, serialOut.String(), controlTranscript.String())
	case conn := <-connCh:
		control = conn
	case <-done.done():
		err := done.result()
		cancel()
		closeManagedDisplayListeners(clipboardListener, displayListener)
		_ = listener.Close()
		vsock.Close()
		if bootWriter != nil {
			_ = bootWriter.Close()
		}
		return nil, transcriptError(err, serialOut.String(), controlTranscript.String())
	case <-ctx.Done():
		cancel()
		closeManagedDisplayListeners(clipboardListener, displayListener)
		_ = listener.Close()
		vsock.Close()
		if bootWriter != nil {
			_ = bootWriter.Close()
		}
		return nil, transcriptError(fmt.Errorf("%w (%s)", ctx.Err(), platform.Summary()), serialOut.String(), controlTranscript.String())
	}

	if _, err := controlTranscript.WaitFor(ctx, 0, func(text string) bool {
		return strings.Contains(text, vmruntime.InstanceReadyMarker) || vmruntime.HasFatalBootText(text)
	}); err != nil {
		cancel()
		closeManagedDisplayListeners(clipboardListener, displayListener)
		_ = control.Close()
		_ = listener.Close()
		vsock.Close()
		if bootWriter != nil {
			_ = bootWriter.Close()
		}
		if ctx.Err() != nil {
			err = fmt.Errorf("%w (%s)", err, platform.Summary())
		}
		return nil, transcriptError(err, serialOut.String(), controlTranscript.String())
	}
	if vmruntime.HasFatalBootText(controlTranscript.String()) {
		cancel()
		closeManagedDisplayListeners(clipboardListener, displayListener)
		_ = control.Close()
		_ = listener.Close()
		vsock.Close()
		if bootWriter != nil {
			_ = bootWriter.Close()
		}
		return nil, transcriptError(fmt.Errorf("guest reported boot failure"), serialOut.String(), controlTranscript.String())
	}
	if err := onlineManagedVCPUs(ctx, control, controlTranscript, cpus); err != nil {
		cancel()
		closeManagedDisplayListeners(clipboardListener, displayListener)
		_ = control.Close()
		_ = listener.Close()
		vsock.Close()
		if bootWriter != nil {
			_ = bootWriter.Close()
		}
		return nil, transcriptError(err, serialOut.String(), controlTranscript.String())
	}
	if err := emitManagedBootStatus(onEvent, "guest ready"); err != nil {
		cancel()
		closeManagedDisplayListeners(clipboardListener, displayListener)
		_ = control.Close()
		_ = listener.Close()
		vsock.Close()
		if bootWriter != nil {
			_ = bootWriter.Close()
		}
		return nil, err
	}

	return &ManagedSession{
		cancel:            cancel,
		done:              done,
		control:           control,
		listener:          listener,
		clipboardListener: clipboardListener,
		displayListener:   displayListener,
		vsock:             vsock,
		desktop:           desktop,
		bootWriter:        bootWriter,
		transcript:        controlTranscript,
		serialOut:         serialOut,
		platform:          platform,
		dmesg:             dmesg,
	}, nil
}

func newManagedDesktop(backend *virtio.SimpleVsockBackend, opts ManagedSessionOptions) (*virtio.Desktop, []virtio.MMIODevice, virtio.VsockListener, virtio.VsockListener, error) {
	width, height := opts.DisplayWidth, opts.DisplayHeight
	if width == 0 && height == 0 {
		return nil, nil, nil, nil, nil
	}
	framebuffer, err := virtio.NewFramebuffer(int(width), int(height))
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("create display: %w", err)
	}
	keyboard := virtio.NewKeyboardInput(amd64vm.KeyboardBase, amd64vm.KeyboardSize, amd64vm.KeyboardIRQ)
	pointer := virtio.NewAbsolutePointerInput(amd64vm.PointerBase, amd64vm.PointerSize, amd64vm.PointerIRQ, width, height)
	relativePointer := virtio.NewRelativePointerInput(amd64vm.RelativePointerBase, amd64vm.RelativePointerSize, amd64vm.RelativePointerIRQ)
	clipboard := virtio.NewClipboard()
	clipboardListener, err := backend.Listen(vmruntime.ClipboardPort)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("listen for guest clipboard bridge: %w", err)
	}
	displayListener, err := backend.Listen(vmruntime.DisplayPort)
	if err != nil {
		_ = clipboardListener.Close()
		return nil, nil, nil, nil, fmt.Errorf("listen for guest display bridge: %w", err)
	}
	var renderer virtio.GPURenderer
	if opts.Accelerated3D {
		renderer, err = virgl.NewHostRenderer()
		if err != nil {
			closeManagedDisplayListeners(clipboardListener, displayListener)
			return nil, nil, nil, nil, fmt.Errorf("%w: %w", virgl.ErrRendererInit, err)
		}
	}
	gpu := virtio.NewGPUWithRenderer(amd64vm.GPUBase, amd64vm.GPUSize, amd64vm.GPUIRQ, framebuffer, renderer)
	desktop := &virtio.Desktop{
		Framebuffer:     framebuffer,
		GPU:             gpu,
		Keyboard:        keyboard,
		Pointer:         pointer,
		RelativePointer: relativePointer,
		Clipboard:       clipboard,
	}
	return desktop, []virtio.MMIODevice{gpu, keyboard, pointer, relativePointer}, clipboardListener, displayListener, nil
}

func closeManagedDisplayListeners(clipboardListener, displayListener io.Closer) {
	if clipboardListener != nil {
		_ = clipboardListener.Close()
	}
	if displayListener != nil {
		_ = displayListener.Close()
	}
}

func (s *ManagedSession) Desktop() *virtio.Desktop {
	if s == nil {
		return nil
	}
	return s.desktop
}

func (s *ManagedSession) waitForTranscriptCommand(ctx context.Context, start int, commandID string, predicate func(string) bool) (string, error) {
	if s == nil || s.transcript == nil {
		return "", fmt.Errorf("managed session is not running")
	}
	waitCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		segment string
		err     error
	}
	resultCh := make(chan result, 1)
	go func() {
		segment, err := s.transcript.WaitForCommand(waitCtx, start, commandID, predicate)
		resultCh <- result{segment: segment, err: err}
	}()
	finalCheck := func() (string, bool) {
		select {
		case res := <-resultCh:
			if res.err == nil {
				return res.segment, true
			}
		default:
		}
		// Give bytes already delivered by the guest one final bounded parse so
		// a completed command is not reported as failed when exit or timeout
		// fires in the same scheduler turn.
		finalCtx, cancelFinal := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancelFinal()
		segment, err := s.transcript.WaitForCommand(finalCtx, start, commandID, predicate)
		if err == nil {
			return segment, true
		}
		return "", false
	}
	select {
	case res := <-resultCh:
		if res.err != nil {
			if segment, ok := finalCheck(); ok {
				return segment, nil
			}
		}
		return res.segment, res.err
	case <-s.done.done():
		if segment, ok := finalCheck(); ok {
			return segment, nil
		}
		return "", sessionExitError(s.done.result())
	case <-ctx.Done():
		if segment, ok := finalCheck(); ok {
			return segment, nil
		}
		return "", ctx.Err()
	}
}

func (s *ManagedSession) Exec(ctx context.Context, req client.ExecRequest) (client.ExecResponse, error) {
	if len(req.Command) == 0 {
		return client.ExecResponse{}, fmt.Errorf("exec command is required")
	}
	id := strconv.FormatUint(s.nextID.Add(1), 10)
	start := s.transcript.Len()
	releaseTranscript := s.transcript.RetainFrom(start)
	defer releaseTranscript()
	execReq := req
	execReq.Kind = "exec_inline"
	if err := s.sendExecMessage(managedagent.ExecRequest(id, execReq)); err != nil {
		return client.ExecResponse{}, transcriptError(err, s.serialOut.String(), s.transcript.String())
	}
	segment, err := s.waitForTranscriptCommand(ctx, start, id, func(text string) bool {
		_, _, _, ok := vmruntime.ExtractManagedExecResult(text, id, s.dmesg)
		return ok
	})
	if err != nil {
		if ctx.Err() != nil {
			s.terminateExecAndWait(id, start)
		}
		return client.ExecResponse{}, transcriptError(s.withPlatformSummary(err), s.serialOut.String(), s.transcript.String())
	}
	code, output, usage, ok := vmruntime.ExtractManagedExecResult(segment, id, s.dmesg)
	if !ok {
		return client.ExecResponse{}, transcriptError(fmt.Errorf("exec did not produce a complete result"), s.serialOut.String(), s.transcript.String())
	}
	if s.dmesg {
		output = s.serialOut.String() + "\n[control]\n" + output
	}
	return client.ExecResponse{ExitCode: code, Output: output, Usage: usage}, nil
}

func (s *ManagedSession) Flush(ctx context.Context) error {
	id := strconv.FormatUint(s.nextID.Add(1), 10)
	start := s.transcript.Len()
	releaseTranscript := s.transcript.RetainFrom(start)
	defer releaseTranscript()
	if err := s.sendExecMessage(managedagent.SyncRequest(id)); err != nil {
		return transcriptError(err, s.serialOut.String(), s.transcript.String())
	}
	segment, err := s.waitForTranscriptCommand(ctx, start, id, func(text string) bool {
		_, _, _, ok := vmruntime.ExtractManagedExecResult(text, id, s.dmesg)
		return ok
	})
	if err != nil {
		return transcriptError(s.withPlatformSummary(err), s.serialOut.String(), s.transcript.String())
	}
	code, output, _, ok := vmruntime.ExtractManagedExecResult(segment, id, s.dmesg)
	if !ok {
		return transcriptError(fmt.Errorf("sync did not produce a complete result"), s.serialOut.String(), s.transcript.String())
	}
	if code != 0 {
		return transcriptError(fmt.Errorf("sync exited with status %d: %s", code, output), s.serialOut.String(), s.transcript.String())
	}
	return nil
}

func (s *ManagedSession) ConsoleHistory(context.Context) (string, error) {
	if s == nil || s.serialOut == nil {
		return "", nil
	}
	return s.serialOut.String(), nil
}

func (s *ManagedSession) ExecStream(ctx context.Context, req client.ExecRequest, inputs <-chan client.ExecInput, onEvent func(client.ExecEvent) error) error {
	if (req.Kind == "" || req.Kind == "exec") && len(req.Command) == 0 {
		return fmt.Errorf("exec command is required")
	}
	id := s.nextExecID()
	start := s.transcript.Len()
	reader := s.transcript.RetainReader(start)
	defer reader.Close()
	if err := s.sendExecStart(id, req); err != nil {
		return transcriptError(err, s.serialOut.String(), s.transcript.String())
	}
	var cancelInputs context.CancelFunc
	var inputsDone chan struct{}
	if inputs != nil {
		inputCtx, cancel := context.WithCancel(ctx)
		cancelInputs = cancel
		inputsDone = make(chan struct{})
		go func() {
			defer close(inputsDone)
			s.forwardExecInputs(inputCtx, id, inputs)
		}()
	} else if len(req.Stdin) == 0 && !req.TTY {
		if err := s.sendStdinClose(id); err != nil {
			return transcriptError(err, s.serialOut.String(), s.transcript.String())
		}
	}
	err := s.streamExecEvents(ctx, start, id, reader, onEvent)
	if cancelInputs != nil {
		cancelInputs()
		<-inputsDone
	}
	return err
}

func (s *ManagedSession) nextExecID() string {
	return strconv.FormatUint(s.nextID.Add(1), 10)
}

func (s *ManagedSession) sendExecStart(id string, req client.ExecRequest) error {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	return managedagent.Send(s.control, managedagent.ExecRequest(id, req))
}

func (s *ManagedSession) forwardExecInputs(ctx context.Context, id string, inputs <-chan client.ExecInput) {
	managedagent.ForwardInputs(ctx, id, inputs, s.sendExecMessage)
}

func (s *ManagedSession) sendExecInput(id string, input client.ExecInput) error {
	msg, ok := managedagent.InputRequest(id, input)
	if !ok {
		return nil
	}
	return s.sendExecMessage(msg)
}

func (s *ManagedSession) sendStdinClose(id string) error {
	return s.sendExecMessage(managedagent.StdinCloseRequest(id))
}

func (s *ManagedSession) sendExecMessage(msg vmruntime.ManagedExecRequest) error {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	if err := managedagent.Send(s.control, msg); err != nil {
		return err
	}
	if s.vsock != nil {
		return s.vsock.Kick()
	}
	return nil
}

func (s *ManagedSession) streamExecEvents(ctx context.Context, start int, id string, reader vmruntime.TranscriptReader, onEvent func(client.ExecEvent) error) error {
	err := managedsession.StreamExecEvents(ctx, managedsession.StreamExecOptions{
		Transcript: s.transcript,
		Reader:     reader,
		Start:      start,
		ID:         id,
		OnEvent:    onEvent,
		OnCallbackFail: func() {
			s.terminateExecAndWait(id, start)
		},
		OnContextDone: func() {
			s.terminateExecAndWait(id, start)
		},
		Wait: func(context.Context) error {
			select {
			case <-s.done.done():
				vmErr := s.done.result()
				if vmErr == nil {
					return fmt.Errorf("VM exited during exec")
				}
				return fmt.Errorf("VM exited during exec: %w", vmErr)
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(5 * time.Millisecond):
				return nil
			}
		},
	})
	if err != nil {
		return transcriptError(s.withPlatformSummary(err), s.serialOut.String(), s.transcript.String())
	}
	return nil
}

func (s *ManagedSession) withPlatformSummary(err error) error {
	if err == nil || s == nil || s.platform == nil {
		return err
	}
	return fmt.Errorf("%w (%s)", err, s.platform.Summary())
}

func (s *ManagedSession) terminateExecAndWait(id string, start int) {
	_ = s.sendExecInput(id, client.ExecInput{Kind: "signal", Signal: "TERM"})
	if s.waitForExecExit(id, start, execTerminateGrace) {
		return
	}
	_ = s.sendExecInput(id, client.ExecInput{Kind: "signal", Signal: "KILL"})
	_ = s.waitForExecExit(id, start, execKillWait)
}

func (s *ManagedSession) waitForExecExit(id string, start int, timeout time.Duration) bool {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_, err := s.transcript.WaitForCommand(ctx, start, id, func(text string) bool {
		return strings.Contains(text, vmruntime.CommandExitMarkerPref+id+":")
	})
	return err == nil
}

func (s *ManagedSession) Wait() error {
	return s.waitDone()
}

func (s *ManagedSession) waitDone() error {
	if s == nil || s.done == nil {
		return nil
	}
	return s.done.wait()
}

func (s *ManagedSession) waitDoneTimeout(timeout time.Duration) error {
	if s == nil || s.done == nil {
		return nil
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-s.done.done():
		return s.done.result()
	case <-timer.C:
		return fmt.Errorf("timed out waiting for managed session to stop")
	}
}

func (s *ManagedSession) Close() error {
	if s == nil {
		return nil
	}
	if s.cancel != nil {
		s.cancel()
	}
	waitErr := s.waitDoneTimeout(15 * time.Second)
	if s.control != nil {
		_ = s.control.Close()
	}
	if s.listener != nil {
		_ = s.listener.Close()
	}
	closeManagedDisplayListeners(s.clipboardListener, s.displayListener)
	if s.vsock != nil {
		_ = s.vsock.Close()
	}
	if s.bootWriter != nil {
		_ = s.bootWriter.Close()
	}
	if waitErr != nil && !errors.Is(waitErr, context.Canceled) {
		return waitErr
	}
	return nil
}

func transcriptError(err error, serialText, controlText string) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w\nserial:\n%s\ncontrol:\n%s", err, serialText, controlText)
}
