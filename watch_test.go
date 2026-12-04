package nirilayout

import (
	"encoding/json"
	"testing"
)

func outputsFromJSON(t *testing.T, s string) map[string]niriOutput {
	t.Helper()
	var m map[string]niriOutput
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("bad test fixture: %v", err)
	}
	return m
}

func TestAnyActive(t *testing.T) {
	cases := map[string]struct {
		json string
		want bool
	}{
		"one active":       {`{"eDP-1":{"logical":{"x":0,"y":0}}}`, true},
		"one off":          {`{"eDP-1":{"logical":null}}`, false},
		"empty":            {`{}`, false},
		"off plus active":  {`{"eDP-1":{"logical":null},"HDMI-A-2":{"logical":{"x":0,"y":0}}}`, true},
		"both off (black)": {`{"eDP-1":{"logical":null},"HDMI-A-2":{"logical":null}}`, false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if got := anyActive(outputsFromJSON(t, c.json)); got != c.want {
				t.Errorf("anyActive = %v, want %v", got, c.want)
			}
		})
	}
}

func TestConnectedNames(t *testing.T) {
	got := connectedNames(outputsFromJSON(t, `{"eDP-1":{"logical":null},"HDMI-A-2":{"logical":{"x":0}}}`))
	if !got["eDP-1"] || !got["HDMI-A-2"] {
		t.Errorf("connectedNames missing a connector: %v", got)
	}
	if got["DP-3"] {
		t.Errorf("connectedNames reported a disconnected output as connected: %v", got)
	}
}

// layouts modelling the user's real setup: eDP-1 is the laptop panel, HDMI-A-2
// the external monitor. parseLayoutFromConfig strips `off` outputs, so
// Outputs holds only the enabled ones.
func testLayouts() []Layout {
	return []Layout{
		{Name: "External Only", Path: "/ext_only", Outputs: []*Output{{Name: "HDMI-A-2"}}},
		{Name: "Laptop Only", Path: "/laptop_only", Outputs: []*Output{{Name: "eDP-1"}}},
		{Name: "External Right", Path: "/ext_right", Outputs: []*Output{{Name: "eDP-1"}, {Name: "HDMI-A-2"}}},
	}
}

func TestPickSafeLayout_AutoPick(t *testing.T) {
	layouts := testLayouts()

	t.Run("only laptop connected picks Laptop Only", func(t *testing.T) {
		l, ok := pickSafeLayout(layouts, map[string]bool{"eDP-1": true}, "")
		if !ok || l.Name != "Laptop Only" {
			t.Fatalf("got (%q, %v), want Laptop Only", l.Name, ok)
		}
	})

	t.Run("both connected prefers the dual layout", func(t *testing.T) {
		l, ok := pickSafeLayout(layouts, map[string]bool{"eDP-1": true, "HDMI-A-2": true}, "")
		if !ok || l.Name != "External Right" {
			t.Fatalf("got (%q, %v), want External Right", l.Name, ok)
		}
	})

	t.Run("only external connected picks External Only", func(t *testing.T) {
		l, ok := pickSafeLayout(layouts, map[string]bool{"HDMI-A-2": true}, "")
		if !ok || l.Name != "External Only" {
			t.Fatalf("got (%q, %v), want External Only", l.Name, ok)
		}
	})

	t.Run("nothing connected finds nothing", func(t *testing.T) {
		if _, ok := pickSafeLayout(layouts, map[string]bool{}, ""); ok {
			t.Fatal("expected no applicable layout")
		}
	})
}

func TestPickSafeLayout_ExplicitFallback(t *testing.T) {
	layouts := testLayouts()

	t.Run("matches by name case-insensitively", func(t *testing.T) {
		l, ok := pickSafeLayout(layouts, nil, "laptop only")
		if !ok || l.Name != "Laptop Only" {
			t.Fatalf("got (%q, %v), want Laptop Only", l.Name, ok)
		}
	})

	t.Run("returns applicable-or-not as named, ignoring connected set", func(t *testing.T) {
		// The user is trusted to name a sensible fallback; the connected set is
		// not consulted for an explicit fallback.
		l, ok := pickSafeLayout(layouts, map[string]bool{}, "External Only")
		if !ok || l.Name != "External Only" {
			t.Fatalf("got (%q, %v), want External Only", l.Name, ok)
		}
	})

	t.Run("unknown name is reported as not found", func(t *testing.T) {
		if _, ok := pickSafeLayout(layouts, nil, "Nonexistent"); ok {
			t.Fatal("expected unknown fallback to be not found")
		}
	})
}

// Fixtures for decide: the laptop panel alone, both outputs on, and the
// external monitor unplugged while a layout kept the panel off (black screen).
const (
	laptopOnly   = `{"eDP-1":{"logical":{"x":0,"y":0}}}`
	bothOn       = `{"eDP-1":{"logical":{"x":0,"y":0}},"HDMI-A-2":{"logical":{"x":1920,"y":0}}}`
	panelOffOnly = `{"eDP-1":{"logical":null}}`
)

// mirroredLayout is a dual layout with hooks, like the user's "Laptop Mirrored".
func mirroredLayout() Layout {
	return Layout{
		Name: "Laptop Mirrored", Path: "/mirrored", OnApply: "mirror start", OnLeave: "mirror stop",
		Outputs: []*Output{{Name: "eDP-1"}, {Name: "HDMI-A-2"}},
	}
}

func TestDecide_RecoverThenRestore(t *testing.T) {
	layouts := testLayouts()
	var s watchState

	// External Only is active, then the external monitor is unplugged.
	if a := s.decide(layouts, "/ext_only", outputsFromJSON(t, bothOn), ""); a.kind != watchNone {
		t.Fatalf("first check: got %v, want none", a.kind)
	}
	a := s.decide(layouts, "/ext_only", outputsFromJSON(t, panelOffOnly), "")
	if a.kind != watchRecover || a.layout.Name != "Laptop Only" {
		t.Fatalf("unplug: got (%v, %q), want recover to Laptop Only", a.kind, a.layout.Name)
	}

	// Laptop Only is now written and the panel is on; nothing to do yet.
	if a := s.decide(layouts, "/laptop_only", outputsFromJSON(t, laptopOnly), ""); a.kind != watchNone {
		t.Fatalf("after recovery: got %v, want none", a.kind)
	}

	// The monitor comes back: External Only is restored, once.
	a = s.decide(layouts, "/laptop_only", outputsFromJSON(t, bothOn), "")
	if a.kind != watchRestore || a.layout.Name != "External Only" {
		t.Fatalf("replug: got (%v, %q), want restore of External Only", a.kind, a.layout.Name)
	}
	if a := s.decide(layouts, "/ext_only", outputsFromJSON(t, bothOn), ""); a.kind != watchNone {
		t.Fatalf("after restore: got %v, want none", a.kind)
	}
}

func TestDecide_BootWithoutMonitorRestoresLater(t *testing.T) {
	layouts := testLayouts()
	var s watchState

	// First check ever, with the panel off and the monitor missing.
	a := s.decide(layouts, "/ext_only", outputsFromJSON(t, panelOffOnly), "")
	if a.kind != watchRecover {
		t.Fatalf("boot: got %v, want recover", a.kind)
	}
	s.decide(layouts, "/laptop_only", outputsFromJSON(t, laptopOnly), "")

	a = s.decide(layouts, "/laptop_only", outputsFromJSON(t, bothOn), "")
	if a.kind != watchRestore || a.layout.Name != "External Only" {
		t.Fatalf("monitor plugged later: got (%v, %q), want restore of External Only", a.kind, a.layout.Name)
	}
}

func TestDecide_UserChoiceCancelsRestore(t *testing.T) {
	layouts := testLayouts()
	var s watchState

	s.decide(layouts, "/ext_only", outputsFromJSON(t, panelOffOnly), "")
	s.decide(layouts, "/laptop_only", outputsFromJSON(t, laptopOnly), "")

	// The user picks External Right by hand before the monitor returns.
	if a := s.decide(layouts, "/ext_right", outputsFromJSON(t, laptopOnly), ""); a.kind != watchNone {
		t.Fatalf("user choice: got %v, want none", a.kind)
	}
	if a := s.decide(layouts, "/ext_right", outputsFromJSON(t, bothOn), ""); a.kind == watchRestore {
		t.Fatal("restored a layout although the user had picked another one")
	}
}

func TestDecide_NoRestoreWhenOutputsWereConnected(t *testing.T) {
	// External Only with the monitor still connected but off: the screen is
	// black, yet restoring External Only would make it black again.
	layouts := testLayouts()
	var s watchState
	connectedButOff := `{"eDP-1":{"logical":null},"HDMI-A-2":{"logical":null}}`

	a := s.decide(layouts, "/ext_only", outputsFromJSON(t, connectedButOff), "")
	if a.kind != watchRecover || a.layout.Name != "External Right" {
		t.Fatalf("got (%v, %q), want recover to External Right", a.kind, a.layout.Name)
	}
	if a := s.decide(layouts, "/ext_right", outputsFromJSON(t, bothOn), ""); a.kind != watchNone {
		t.Fatalf("got %v, want none", a.kind)
	}
}

func TestDecide_ReapplyWhenOutputReconnects(t *testing.T) {
	layouts := append(testLayouts(), mirroredLayout())
	var s watchState

	s.decide(layouts, "/mirrored", outputsFromJSON(t, bothOn), "")

	// Unplugged: the panel stays on, so there is nothing to recover.
	if a := s.decide(layouts, "/mirrored", outputsFromJSON(t, laptopOnly), ""); a.kind != watchNone {
		t.Fatalf("unplug: got %v, want none", a.kind)
	}

	a := s.decide(layouts, "/mirrored", outputsFromJSON(t, bothOn), "")
	if a.kind != watchReapply || a.layout.Name != "Laptop Mirrored" {
		t.Fatalf("replug: got (%v, %q), want reapply of Laptop Mirrored", a.kind, a.layout.Name)
	}
	if a := s.decide(layouts, "/mirrored", outputsFromJSON(t, bothOn), ""); a.kind != watchNone {
		t.Fatalf("next check: got %v, want none (on-apply must run once)", a.kind)
	}
}

func TestDecide_NoReapplyWithoutReconnection(t *testing.T) {
	layouts := append(testLayouts(), mirroredLayout())
	var s watchState

	// Startup with everything connected: on-apply is not run again.
	if a := s.decide(layouts, "/mirrored", outputsFromJSON(t, bothOn), ""); a.kind != watchNone {
		t.Fatalf("startup: got %v, want none", a.kind)
	}

	// The external output turns off without being unplugged (monitor asleep,
	// or niri reloading another layout): no reapply when it turns back on.
	externalOff := `{"eDP-1":{"logical":{"x":0,"y":0}},"HDMI-A-2":{"logical":null}}`
	s.decide(layouts, "/mirrored", outputsFromJSON(t, externalOff), "")
	if a := s.decide(layouts, "/mirrored", outputsFromJSON(t, bothOn), ""); a.kind != watchNone {
		t.Fatalf("output back on: got %v, want none", a.kind)
	}
}

func TestDecide_ReapplyNeedsAHook(t *testing.T) {
	layouts := testLayouts()
	var s watchState

	s.decide(layouts, "/ext_right", outputsFromJSON(t, laptopOnly), "")
	if a := s.decide(layouts, "/ext_right", outputsFromJSON(t, bothOn), ""); a.kind != watchNone {
		t.Fatalf("got %v, want none for a layout without on-apply", a.kind)
	}
}
