package nirilayout

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os/exec"
	"slices"
	"strings"
	"time"
)

var (
	watchFlag    = flag.Bool("watch", false, N("run as a background daemon that reactivates a working output when the active one disappears (cable unplug or boot without an external monitor), instead of showing the GUI"))
	fallbackFlag = flag.String("fallback", "", N("in watch mode, the name of the layout to apply when no output is active; if empty, one is auto-picked from the connected outputs"))
)

const (
	// watchPollInterval is the safety poll that runs independently of niri
	// events, so recovery still happens even if no event fires on a hotplug.
	watchPollInterval = 4 * time.Second
	// watchDebounce coalesces a burst of niri events into a single check.
	watchDebounce = 250 * time.Millisecond
	// watchEventRetry is the backoff before restarting the event-stream
	// subprocess after it exits or fails to start.
	watchEventRetry = 1 * time.Second
)

// niriOutput is the subset of a `niri msg -j outputs` entry we care about. The
// command returns a JSON object keyed by connector name; an output is active
// (drawing a picture) exactly when its "logical" region is non-null. A
// connected-but-off output appears with logical == null; a disconnected output
// is absent from the map entirely.
type niriOutput struct {
	Logical     *niriLogical `json:"logical"`
	Modes       []niriMode   `json:"modes"`
	CurrentMode *int         `json:"current_mode"`
}

// niriLogical is an output's placement in the logical coordinate space. Only
// its presence matters for watch mode; the scale is what the identify overlay
// reports, since it is the number the user writes in their layout file.
type niriLogical struct {
	X     int     `json:"x"`
	Y     int     `json:"y"`
	Scale float64 `json:"scale"`
}

// niriMode is one entry of an output's mode list, in physical pixels.
// CurrentMode indexes into it, and is null for an output that is off.
// RefreshRate is in milli-Hertz: 60049 means 60.049 Hz.
type niriMode struct {
	Width       int `json:"width"`
	Height      int `json:"height"`
	RefreshRate int `json:"refresh_rate"`
}

// niriQueryTimeout bounds a `niri msg` call. Without it a wedged niri socket
// would hang the caller forever — fatal for the identify overlay, which must
// always reach the point where it can tear itself back down.
const niriQueryTimeout = 2 * time.Second

// niriOutputs queries niri for the current output state.
func niriOutputs() (map[string]niriOutput, error) {
	ctx, cancel := context.WithTimeout(context.Background(), niriQueryTimeout)
	defer cancel()

	out, err := exec.CommandContext(ctx, "niri", "msg", "-j", "outputs").Output()
	if err != nil {
		return nil, fmt.Errorf("niri msg outputs: %w", err)
	}
	var outputs map[string]niriOutput
	if err := json.Unmarshal(out, &outputs); err != nil {
		return nil, fmt.Errorf("parsing niri outputs: %w", err)
	}
	return outputs, nil
}

// anyActive reports whether at least one output is currently drawing a picture.
func anyActive(outputs map[string]niriOutput) bool {
	for _, o := range outputs {
		if o.Logical != nil {
			return true
		}
	}
	return false
}

// connectedNames returns the set of connector names niri currently sees,
// whether on or off. A layout is only applicable if every output it enables is
// in this set.
func connectedNames(outputs map[string]niriOutput) map[string]bool {
	set := make(map[string]bool, len(outputs))
	for name := range outputs {
		set[name] = true
	}
	return set
}

// pickSafeLayout chooses the layout to apply when the screen is black.
//
// With an explicit fallback name it returns that layout (matched
// case-insensitively), trusting the user to have named one whose output is
// always available. Otherwise it auto-picks: among layouts whose enabled
// outputs are all connected, it prefers the one lighting up the most outputs,
// so a single laptop panel is used only when nothing better is plugged in.
//
// parseLayoutFromConfig already strips `off` outputs, so layout.Outputs holds
// exactly the outputs a layout enables.
func pickSafeLayout(layouts []Layout, connected map[string]bool, fallback string) (Layout, bool) {
	if fallback != "" {
		for _, l := range layouts {
			if strings.EqualFold(l.Name, fallback) {
				return l, true
			}
		}
		return Layout{}, false
	}

	best := -1
	var bestLayout Layout
	for _, l := range layouts {
		if len(l.Outputs) == 0 {
			continue
		}
		allConnected := len(missingOutputs(l, connected)) == 0
		if allConnected && len(l.Outputs) > best {
			best = len(l.Outputs)
			bestLayout = l
		}
	}
	return bestLayout, best >= 0
}

// RunWatch runs the recovery daemon until the process is killed. It reacts to
// niri events (fast path) and a periodic poll (safety net). Whenever no output
// is active it applies a safe layout so niri reloads and lights a screen back
// up; when the outputs that were missing come back, it restores the layout the
// safe one replaced, and it runs the active layout's on-apply hook again when
// one of its outputs reconnects.
func RunWatch(configDir string, layouts []Layout) error {
	fallback := strings.TrimSpace(*fallbackFlag)
	if fallback != "" {
		if _, ok := pickSafeLayout(layouts, nil, fallback); !ok {
			return fmt.Errorf("fallback layout %q not found; known layouts: %s", fallback, layoutNames(layouts))
		}
	}

	if len(layouts) == 0 {
		return fmt.Errorf("no layouts found in %s (nothing to recover to)", configDir)
	}

	log.Printf("nirilayout: watch mode started (poll every %s, fallback=%q)", watchPollInterval, fallback)

	trigger := make(chan struct{}, 1)
	go pollLoop(trigger)
	go watchEvents(trigger)

	// Check once at startup so a boot with no external monitor recovers even
	// before the first event or poll tick.
	var state watchState
	checkOutputs(&state, configDir, layouts, fallback)

	for range trigger {
		// Coalesce a burst of events into one check, and let niri settle.
		time.Sleep(watchDebounce)
		drain(trigger)
		checkOutputs(&state, configDir, layouts, fallback)
	}
	return nil
}

// watchState is what watch mode remembers between two checks.
type watchState struct {
	// connected is the set of connectors seen at the previous check, nil
	// before the first one. Comparing it with the current set tells when an
	// output has just been plugged back in.
	connected map[string]bool

	// restorePath is the layout that a safe layout replaced because some of
	// its outputs were unplugged, and safePath the safe layout written in its
	// place. Both are empty when there is nothing to restore.
	restorePath string
	safePath    string
}

// watchActionKind is what a check decided to do.
type watchActionKind int

const (
	watchNone    watchActionKind = iota
	watchNoSafe                  // black screen, but no layout can light it up
	watchRecover                 // black screen: apply a safe layout
	watchRestore                 // outputs are back: restore the layout a safe one replaced
	watchReapply                 // an output of the active layout is back: run its on-apply again
)

type watchAction struct {
	kind   watchActionKind
	layout Layout
}

// decide looks at the outputs niri reports and the layout currently written
// to nirilayout.kdl, updates the state and returns what to do. It has no side
// effects besides the state, so it can be tested without niri.
//
// Plugging a monitor back in is detected as a connector that was missing at
// the previous check and is present now. Outputs turning on and off without
// being unplugged (a layout switch, a monitor going to sleep) leave the set of
// connectors unchanged, so they never trigger a restore or an on-apply.
func (s *watchState) decide(layouts []Layout, currentPath string, outputs map[string]niriOutput, fallback string) watchAction {
	connected := connectedNames(outputs)
	previous := s.connected
	s.connected = connected
	current, hasCurrent := findLayout(layouts, currentPath)

	if !anyActive(outputs) {
		safe, ok := pickSafeLayout(layouts, connected, fallback)
		if !ok {
			return watchAction{kind: watchNoSafe}
		}
		if currentPath == safe.Path {
			// Already applied and still black: applying it again would not help.
			return watchAction{}
		}
		// Remember what to go back to, but only when the screen went black
		// because outputs of the layout were unplugged: restoring a layout
		// whose outputs are all connected would just turn the screen black
		// again. A second recovery keeps the layout of the first one.
		if s.restorePath == "" && hasCurrent && len(missingOutputs(current, connected)) > 0 {
			s.restorePath = currentPath
		}
		if s.restorePath != "" {
			s.safePath = safe.Path
		}
		return watchAction{kind: watchRecover, layout: safe}
	}

	if s.restorePath != "" {
		restore, ok := findLayout(layouts, s.restorePath)
		switch {
		case currentPath != s.safePath || !ok:
			// The user picked another layout since the recovery: that choice wins.
			s.restorePath, s.safePath = "", ""
		case len(missingOutputs(restore, connected)) == 0:
			s.restorePath, s.safePath = "", ""
			return watchAction{kind: watchRestore, layout: restore}
		}
	}

	if hasCurrent && current.OnApply != "" && previous != nil &&
		len(missingOutputs(current, previous)) > 0 &&
		len(missingOutputs(current, connected)) == 0 {
		return watchAction{kind: watchReapply, layout: current}
	}

	return watchAction{}
}

// checkOutputs runs one watch-mode check and carries out what decide chose.
func checkOutputs(state *watchState, configDir string, layouts []Layout, fallback string) {
	outputs, err := niriOutputs()
	if err != nil {
		log.Printf("nirilayout: %v", err)
		return
	}

	action := state.decide(layouts, CurrentLayoutPath(configDir, layouts), outputs, fallback)
	switch action.kind {
	case watchNoSafe:
		log.Printf("nirilayout: no active output and no applicable layout (connected: %s)", strings.Join(sortedKeys(connectedNames(outputs)), ", "))
	case watchRecover:
		if err := WriteLayout(action.layout); err != nil {
			log.Printf("nirilayout: failed to apply safe layout %q: %v", action.layout.Name, err)
			return
		}
		log.Printf("nirilayout: no active output — applied safe layout %q", action.layout.Name)
		runApplyHook(action.layout)
	case watchRestore:
		if err := WriteLayout(action.layout); err != nil {
			log.Printf("nirilayout: failed to restore layout %q: %v", action.layout.Name, err)
			return
		}
		log.Printf("nirilayout: outputs are back — restored layout %q", action.layout.Name)
		runApplyHook(action.layout)
	case watchReapply:
		log.Printf("nirilayout: an output of %q is back — running its on-apply again", action.layout.Name)
		runApplyHook(action.layout)
	}
}

// findLayout returns the layout stored at path.
func findLayout(layouts []Layout, path string) (Layout, bool) {
	if path == "" {
		return Layout{}, false
	}
	for _, l := range layouts {
		if l.Path == path {
			return l, true
		}
	}
	return Layout{}, false
}

// pollLoop fires the trigger on a fixed interval, independent of niri events.
func pollLoop(trigger chan<- struct{}) {
	t := time.NewTicker(watchPollInterval)
	defer t.Stop()
	for range t.C {
		notify(trigger)
	}
}

// watchEvents streams niri events and fires the trigger on each one, restarting
// the subprocess if it dies. The event content is irrelevant — any event is
// just a wakeup to re-check the authoritative `niri msg outputs`, since the
// event stream has no dedicated output-change event.
func watchEvents(trigger chan<- struct{}) {
	for {
		cmd := exec.Command("niri", "msg", "event-stream")
		stdout, err := cmd.StdoutPipe()
		if err == nil && cmd.Start() == nil {
			sc := bufio.NewScanner(stdout)
			for sc.Scan() {
				notify(trigger)
			}
			cmd.Wait()
		}
		time.Sleep(watchEventRetry)
	}
}

// notify sends a non-blocking wakeup; a full channel already has a pending
// check, so dropping the signal loses nothing.
func notify(trigger chan<- struct{}) {
	select {
	case trigger <- struct{}{}:
	default:
	}
}

// drain empties any wakeups that queued up while a check was running.
func drain(trigger <-chan struct{}) {
	for {
		select {
		case <-trigger:
		default:
			return
		}
	}
}

func layoutNames(layouts []Layout) string {
	names := make([]string, 0, len(layouts))
	for _, l := range layouts {
		names = append(names, l.Name)
	}
	return strings.Join(names, ", ")
}

func sortedKeys(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
