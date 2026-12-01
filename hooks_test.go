package nirilayout

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseHooks(t *testing.T) {
	config := `
		//! on-apply "mirror.sh start"
		//! on-leave "mirror.sh stop"
		output "eDP-1" {
			mode "1920x1080"
		}
	`
	layout, err := parseLayoutFromConfig("test.kdl", []byte(config))
	if err != nil {
		t.Fatal(err)
	}
	if layout.OnApply != "mirror.sh start" {
		t.Errorf("OnApply = %q", layout.OnApply)
	}
	if layout.OnLeave != "mirror.sh stop" {
		t.Errorf("OnLeave = %q", layout.OnLeave)
	}
}

func TestLayoutApplied(t *testing.T) {
	layout := Layout{Outputs: []*Output{
		{Name: "eDP-1", Position: &Position{X: 0, Y: 0}},
		{Name: "HDMI-A-2", Position: &Position{X: 10000, Y: 0}},
	}}

	cases := []struct {
		name    string
		outputs map[string]niriOutput
		want    bool
	}{
		{
			name: "applied",
			outputs: map[string]niriOutput{
				"eDP-1":    {Logical: &niriLogical{X: 0, Y: 0}},
				"HDMI-A-2": {Logical: &niriLogical{X: 10000, Y: 0}},
			},
			want: true,
		},
		{
			name: "previous layout still in place",
			outputs: map[string]niriOutput{
				"eDP-1":    {Logical: &niriLogical{X: 0, Y: 0}},
				"HDMI-A-2": {Logical: &niriLogical{X: 1920, Y: 0}},
			},
			want: false,
		},
		{
			name: "output still off",
			outputs: map[string]niriOutput{
				"eDP-1":    {Logical: &niriLogical{X: 0, Y: 0}},
				"HDMI-A-2": {},
			},
			want: false,
		},
		{
			name: "output not connected",
			outputs: map[string]niriOutput{
				"eDP-1": {Logical: &niriLogical{X: 0, Y: 0}},
			},
			want: false,
		},
	}
	for _, c := range cases {
		if got := layoutApplied(layout, c.outputs); got != c.want {
			t.Errorf("%s: layoutApplied = %v, want %v", c.name, got, c.want)
		}
	}

	// Without a position, being on is enough.
	noPos := Layout{Outputs: []*Output{{Name: "eDP-1"}}}
	if !layoutApplied(noPos, map[string]niriOutput{"eDP-1": {Logical: &niriLogical{X: 5, Y: 5}}}) {
		t.Error("layout without position: want applied")
	}
}

func TestRunLeaveHook(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "left")
	active := `//! on-leave "touch ` + marker + `"
output "eDP-1" {
    mode "1920x1080"
}
`
	if err := os.WriteFile(filepath.Join(dir, "nirilayout.kdl"), []byte(active), 0o644); err != nil {
		t.Fatal(err)
	}

	runLeaveHook(dir)

	if _, err := os.Stat(marker); err != nil {
		t.Errorf("on-leave command did not run: %v", err)
	}
}

func TestRunLeaveHookWithoutActiveLayout(t *testing.T) {
	// No nirilayout.kdl yet (first run): nothing to leave, and no panic.
	runLeaveHook(t.TempDir())
}
