package sitegen

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// The rotating wireframe behind every page, /wire.svg. An icosahedron
// spins about the axis through one of its vertices, which leans toward the
// viewer, and is drawn in perspective. Five edges meet at a vertex, so a
// turn of 72° shows the same solid again: the keyframes cover one such
// turn and the animation repeats them without a seam. The edges are one
// <path>, and SMIL interpolates its d between the keyframes.

const (
	wireColor  = "#3dff7a" // --green of style.css: an SVG used as a background does not see the page's CSS
	wireFrames = 12        // keyframes per 72° turn
	wireDur    = "6s"      // time per 72° turn
	wireTilt   = 0.45      // radians the spin axis leans toward the viewer
	wireCamera = 7.0       // distance of the eye from the centre, in units of the solid (radius 1.9)
	wireScale  = 34.0      // SVG units per unit of the solid
	wireSize   = 200       // width and height of the view box
)

type vec [3]float64

func (a vec) sub(b vec) vec     { return vec{a[0] - b[0], a[1] - b[1], a[2] - b[2]} }
func (a vec) dot(b vec) float64 { return a[0]*b[0] + a[1]*b[1] + a[2]*b[2] }
func (a vec) norm() vec {
	l := math.Sqrt(a.dot(a))
	return vec{a[0] / l, a[1] / l, a[2] / l}
}
func (a vec) cross(b vec) vec {
	return vec{a[1]*b[2] - a[2]*b[1], a[2]*b[0] - a[0]*b[2], a[0]*b[1] - a[1]*b[0]}
}

// icosahedron returns the 12 vertices (0, ±1, ±φ) and their cyclic
// permutations, and the 30 pairs of them at distance 2, the edges.
func icosahedron() ([]vec, [][2]int) {
	phi := (1 + math.Sqrt(5)) / 2
	var vs []vec
	for _, a := range []float64{-1, 1} {
		for _, b := range []float64{-phi, phi} {
			vs = append(vs, vec{0, a, b}, vec{a, b, 0}, vec{b, 0, a})
		}
	}
	var es [][2]int
	for i := range vs {
		for j := i + 1; j < len(vs); j++ {
			d := vs[i].sub(vs[j])
			if math.Abs(d.dot(d)-4) < 1e-9 {
				es = append(es, [2]int{i, j})
			}
		}
	}
	return vs, es
}

// spinner puts the axis through vs[0] upright: it returns the coordinates
// of a point in a basis whose second axis is that vertex.
func spinner(vs []vec) func(vec) vec {
	up := vs[0].norm()
	side := up.cross(vec{1, 0, 0}).norm()
	front := side.cross(up)
	return func(p vec) vec { return vec{p.dot(side), p.dot(up), p.dot(front)} }
}

// spin turns an upright point by theta about the upright axis.
func spin(p vec, theta float64) vec {
	c, s := math.Cos(theta), math.Sin(theta)
	return vec{float64(p[0]*c) + float64(p[2]*s), p[1], float64(p[2]*c) - float64(p[0]*s)}
}

// project leans p toward the viewer and returns where it lands in the view
// box. The explicit conversions keep the compiler from fusing a multiply
// and an add, which some architectures round differently.
func project(p vec) [2]float64 {
	c, s := math.Cos(wireTilt), math.Sin(wireTilt)
	y := float64(p[1]*c) - float64(p[2]*s)
	z := float64(p[1]*s) + float64(p[2]*c)
	k := wireScale * wireCamera / (wireCamera - z)
	return [2]float64{wireSize/2 + float64(p[0]*k), wireSize/2 - float64(y*k)}
}

// wireFramesXY returns the projected vertices for each keyframe. The last
// keyframe is the first one with the vertices renamed by the 72° symmetry,
// not a new projection, so the loop closes exactly despite rounding.
func wireFramesXY(vs []vec) [][][2]float64 {
	up := spinner(vs)
	frames := make([][][2]float64, wireFrames+1)
	for f := range wireFrames {
		theta := 2 * math.Pi / 5 * float64(f) / wireFrames
		for _, v := range vs {
			frames[f] = append(frames[f], project(spin(up(v), theta)))
		}
	}
	for _, v := range vs {
		turned := spin(up(v), 2*math.Pi/5)
		match := -1
		for j, w := range vs {
			if d := turned.sub(up(w)); d.dot(d) < 1e-9 {
				match = j
			}
		}
		if match < 0 {
			panic("wire: a 72° turn does not map the icosahedron onto itself")
		}
		frames[wireFrames] = append(frames[wireFrames], frames[0][match])
	}
	return frames
}

// wirePath draws the edges at one keyframe, one "M x y L x y" per edge.
func wirePath(xy [][2]float64, es [][2]int) string {
	n := func(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) }
	var b strings.Builder
	for _, e := range es {
		p, q := xy[e[0]], xy[e[1]]
		fmt.Fprintf(&b, "M%s %sL%s %s", n(p[0]), n(p[1]), n(q[0]), n(q[1]))
	}
	return b.String()
}

// wireSVG returns /wire.svg. The path is drawn twice: wide and faint for
// the glow, then thin.
func wireSVG() []byte {
	vs, es := icosahedron()
	var values []string
	for _, xy := range wireFramesXY(vs) {
		values = append(values, wirePath(xy, es))
	}
	return fmt.Appendf(nil, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" fill="none" stroke="%s" stroke-linecap="round">
<defs><path id="w" d="%s"><animate attributeName="d" dur="%s" repeatCount="indefinite" values="%s"/></path></defs>
<use href="#w" stroke-width="5" stroke-opacity="0.18"/>
<use href="#w" stroke-width="1.2"/>
</svg>
`, wireSize, wireSize, wireColor, values[0], wireDur, strings.Join(values, ";"))
}
