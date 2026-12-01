package nirilayout

import (
	"context"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

const (
	// leaveHookTimeout bounds an on-leave command. It runs before the new
	// layout is written, so a hung command must not block the switch forever.
	leaveHookTimeout = 5 * time.Second
	// applyHookWait is how long nirilayout waits for niri to bring the new
	// layout's outputs up before running on-apply anyway.
	applyHookWait = 5 * time.Second
	// applyHookPoll is the interval between two output checks while waiting.
	applyHookPoll = 100 * time.Millisecond
)

// pendingApply is the layout the GUI just wrote, whose on-apply hook still has
// to run. The GUI cannot wait for niri on its own thread without freezing the
// picker, so the wait happens in RunPendingApplyHook once the window is gone.
var pendingApply *Layout

// runLeaveHook runs the on-leave command of the layout currently written to
// nirilayout.kdl, and waits for it to finish. The command lives in the file
// itself: nirilayout.kdl is a copy of the active layout, `//!` lines included,
// so no list of layouts is needed to find it. A missing or unparsable file
// just means there is nothing to leave.
func runLeaveHook(configDir string) {
	data, err := os.ReadFile(filepath.Join(configDir, "nirilayout.kdl"))
	if err != nil {
		return
	}
	current, err := parseLayoutFromConfig("nirilayout.kdl", data)
	if err != nil || current.OnLeave == "" {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), leaveHookTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "sh", "-c", current.OnLeave)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		log.Printf("nirilayout: on-leave command %q failed: %v", current.OnLeave, err)
	}
}

// runApplyHook waits until niri shows the layout's outputs, then starts its
// on-apply command detached from nirilayout, in a session of its own: the GUI
// exits right after, and the command (e.g. a screen mirror) must outlive it.
//
// The wait matters because niri reloads nirilayout.kdl asynchronously: right
// after the write, the outputs are still where the previous layout put them,
// and a command that looks at them would see the old arrangement. If niri does
// not catch up within applyHookWait the command runs anyway.
func runApplyHook(layout Layout) {
	if layout.OnApply == "" {
		return
	}

	if !waitForLayout(layout, applyHookWait) {
		log.Printf("nirilayout: outputs of %q not ready after %s, running on-apply anyway", layout.Name, applyHookWait)
	}

	cmd := exec.Command("sh", "-c", layout.OnApply)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		log.Printf("nirilayout: on-apply command %q failed to start: %v", layout.OnApply, err)
		return
	}
	// Reap it if this process lives long enough (watch mode); otherwise it is
	// reparented when nirilayout exits.
	go cmd.Wait()
}

// RunPendingApplyHook runs the on-apply hook of the layout the GUI wrote, if
// any. main calls it after the GUI has closed.
func RunPendingApplyHook() {
	if pendingApply == nil {
		return
	}
	runApplyHook(*pendingApply)
	pendingApply = nil
}

// waitForLayout polls niri until the layout's outputs are applied, or the
// timeout expires. It reports whether they were.
func waitForLayout(layout Layout, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		outputs, err := niriOutputs()
		if err == nil && layoutApplied(layout, outputs) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(applyHookPoll)
	}
}

// layoutApplied reports whether every output the layout enables is on, and at
// the position the layout gives it. The position is what tells the new layout
// apart from the previous one when both turn on the same outputs.
func layoutApplied(layout Layout, outputs map[string]niriOutput) bool {
	for _, o := range layout.Outputs {
		got, ok := outputs[o.Name]
		if !ok || got.Logical == nil {
			return false
		}
		if o.Position != nil && (got.Logical.X != o.Position.X || got.Logical.Y != o.Position.Y) {
			return false
		}
	}
	return true
}
