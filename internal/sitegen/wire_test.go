package sitegen

import (
	"bytes"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	wireValuesRE = regexp.MustCompile(` values="([^"]*)"`)
	wireDRE      = regexp.MustCompile(` d="([^"]*)"`)
	wireSegRE    = regexp.MustCompile(`M([\d.]+) ([\d.]+)L([\d.]+) ([\d.]+)`)
)

// wireSegments reads the edges of one keyframe as a sorted list, with the
// two ends of each edge in a fixed order, so that two keyframes compare as
// drawings rather than as strings.
func wireSegments(t *testing.T, path string) []string {
	t.Helper()
	ms := wireSegRE.FindAllStringSubmatch(path, -1)
	var whole strings.Builder
	var segs []string
	for _, m := range ms {
		whole.WriteString(m[0])
		a, b := m[1]+" "+m[2], m[3]+" "+m[4]
		if b < a {
			a, b = b, a
		}
		segs = append(segs, a+"-"+b)
	}
	if whole.String() != path {
		t.Fatalf("keyframe is not a list of M x y L x y segments: %.80q", path)
	}
	slices.Sort(segs)
	return segs
}

func TestWireSVG(t *testing.T) {
	svg := wireSVG()
	if !bytes.Equal(svg, wireSVG()) {
		t.Fatal("two runs differ")
	}
	// Brainfuck serves the file on every page view.
	if len(svg) >= 15000 {
		t.Errorf("wire.svg is %d bytes, want less than 15000", len(svg))
	}
	values := wireValuesRE.FindSubmatch(svg)
	d := wireDRE.FindSubmatch(svg)
	if values == nil || d == nil {
		t.Fatalf("no animated path in %.200s", svg)
	}
	frames := strings.Split(string(values[1]), ";")
	if len(frames) < 3 {
		t.Fatalf("%d keyframes", len(frames))
	}
	if string(d[1]) != frames[0] {
		t.Error("the still path is not the first keyframe")
	}
	first := wireSegments(t, frames[0])
	for i, f := range frames {
		segs := wireSegments(t, f)
		if len(segs) != 30 {
			t.Errorf("keyframe %d has %d edges, want the 30 of an icosahedron", i, len(segs))
		}
		if i > 0 && i < len(frames)-1 && slices.Equal(segs, first) {
			t.Errorf("keyframe %d looks like the first: the solid does not turn", i)
		}
	}
	// The loop has no seam: the last keyframe draws what the first does.
	if last := wireSegments(t, frames[len(frames)-1]); !slices.Equal(last, first) {
		t.Errorf("the last keyframe differs from the first:\n%v\n%v", last, first)
	}
}
