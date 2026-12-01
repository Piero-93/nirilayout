package nirilayout

import "testing"

func TestCompactGaps(t *testing.T) {
	rect := func(x, y, w, h int) placedOutput {
		return placedOutput{xp: x, yp: y, wp: w, hp: h}
	}
	pos := func(p []placedOutput) [][2]int {
		got := make([][2]int, len(p))
		for i, o := range p {
			got[i] = [2]int{o.xp, o.yp}
		}
		return got
	}

	cases := []struct {
		name  string
		input []placedOutput
		want  [][2]int
	}{
		{
			name:  "adjacent outputs stay as they are",
			input: []placedOutput{rect(0, 0, 1920, 1080), rect(1920, 0, 1920, 1080)},
			want:  [][2]int{{0, 0}, {1920, 0}},
		},
		{
			name:  "a far output is pulled close, keeping a small gap",
			input: []placedOutput{rect(0, 0, 1920, 1080), rect(10000, 0, 1920, 1080)},
			want:  [][2]int{{0, 0}, {1920 + 1920/previewGapFraction, 0}},
		},
		{
			name:  "a small gap is kept as is",
			input: []placedOutput{rect(0, 0, 1920, 1080), rect(2000, 0, 1920, 1080)},
			want:  [][2]int{{0, 0}, {2000, 0}},
		},
		{
			name:  "negative positions move to the origin",
			input: []placedOutput{rect(-1920, 0, 1920, 1080), rect(0, 0, 1920, 1080)},
			want:  [][2]int{{0, 0}, {1920, 0}},
		},
		{
			name:  "a lone output away from the origin moves to it",
			input: []placedOutput{rect(1920, 500, 1920, 1080)},
			want:  [][2]int{{0, 0}},
		},
		{
			name:  "stacked outputs keep their offset inside a run",
			input: []placedOutput{rect(0, 0, 1920, 1080), rect(480, 1080, 960, 540)},
			want:  [][2]int{{0, 0}, {480, 1080}},
		},
		{
			name:  "vertical gaps are compacted too",
			input: []placedOutput{rect(0, 0, 1920, 1080), rect(0, 9000, 1920, 1080)},
			want:  [][2]int{{0, 0}, {0, 1080 + 1080/previewGapFraction}},
		},
	}
	for _, c := range cases {
		got := pos(compactGaps(c.input))
		for i := range c.want {
			if got[i] != c.want[i] {
				t.Errorf("%s: got %v, want %v", c.name, got, c.want)
				break
			}
		}
	}
}
