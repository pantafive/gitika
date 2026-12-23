package bell

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
)

// tracePath outlines one part with marching squares over its supersampled coverage, then drops points that stay
// within a quarter of an output unit of the line through their neighbours.
func tracePath(b rect, p part, place placement) string {
	g := sampleCoverage(b, p)
	links := g.links()
	var d strings.Builder
	// Loops start at their lowest edge id, so the output does not depend on map order.
	visited := map[int]bool{}
	for _, start := range slices.Sorted(maps.Keys(links)) {
		if visited[start] {
			continue
		}
		var loop [][2]float64
		prev, cur := -1, start
		for !visited[cur] {
			visited[cur] = true
			loop = append(loop, g.point(cur, place))
			next := links[cur][0]
			if next == prev || visited[next] {
				next = links[cur][1]
			}
			prev, cur = cur, next
		}
		writeLoop(&d, simplifyLoop(loop, 0.25))
	}
	return strings.TrimSpace(d.String())
}

// coverage is the share of one part over a grid of points spaced step apart from (x0, y0), with a blank margin.
type coverage struct {
	x0, y0, step float64
	nx, ny       int
	field        []float64
}

func sampleCoverage(b rect, p part) coverage {
	const cells, sub = 1400, 4
	step := (b.y1 - b.y0) / cells
	g := coverage{x0: b.x0 - 2*step, y0: b.y0 - 2*step, step: step, nx: int((b.x1-b.x0)/step) + 4, ny: cells + 4}
	g.field = make([]float64, (g.nx+1)*(g.ny+1))
	for j := 1; j < g.ny; j++ {
		for i := 1; i < g.nx; i++ {
			hits := 0
			for sy := range sub {
				for sx := range sub {
					x := g.x0 + (float64(i)-0.5+(float64(sx)+0.5)/sub)*step
					y := g.y0 + (float64(j)-0.5+(float64(sy)+0.5)/sub)*step
					if partAt(x, y) == p {
						hits++
					}
				}
			}
			g.field[j*(g.nx+1)+i] = float64(hits) / (sub * sub)
		}
	}
	return g
}

func (g coverage) at(i, j int) float64 { return g.field[j*(g.nx+1)+i] }

// Edge ids: 2*(j*(nx+1)+i) for the edge right of grid point (i, j), +1 for the edge below it.
func (g coverage) horizontal(i, j int) int { return 2 * (j*(g.nx+1) + i) }
func (g coverage) vertical(i, j int) int   { return 2*(j*(g.nx+1)+i) + 1 }

// point is where the half-coverage contour crosses an edge, on the output canvas.
func (g coverage) point(edge int, place placement) [2]float64 {
	k := edge / 2
	i, j := k%(g.nx+1), k/(g.nx+1)
	i2, j2 := i+1, j
	if edge%2 == 1 {
		i2, j2 = i, j+1
	}
	a, c := g.at(i, j), g.at(i2, j2)
	t := (0.5 - a) / (c - a)
	cx, cy := place.canvas(g.x0+(float64(i)+t*float64(i2-i))*g.step, g.y0+(float64(j)+t*float64(j2-j))*g.step)
	return [2]float64{cx, cy}
}

// links joins the edges each grid cell's contour segment crosses; every crossed edge gets two neighbours.
func (g coverage) links() map[int][]int {
	links := map[int][]int{}
	link := func(a, c int) {
		links[a] = append(links[a], c)
		links[c] = append(links[c], a)
	}
	for j := range g.ny {
		for i := range g.nx {
			g.linkCell(i, j, link)
		}
	}
	return links
}

func (g coverage) linkCell(i, j int, link func(a, c int)) {
	tl, tr, br, bl := g.at(i, j) >= 0.5, g.at(i+1, j) >= 0.5, g.at(i+1, j+1) >= 0.5, g.at(i, j+1) >= 0.5
	top, right, bottom, left := g.horizontal(i, j), g.vertical(i+1, j), g.horizontal(i, j+1), g.vertical(i, j)
	var crossed []int
	for _, side := range []struct {
		edge     int
		from, to bool
	}{{top, tl, tr}, {right, tr, br}, {bottom, br, bl}, {left, bl, tl}} {
		if side.from != side.to {
			crossed = append(crossed, side.edge)
		}
	}
	switch len(crossed) {
	case 2:
		link(crossed[0], crossed[1])
	case 4:
		centre := (g.at(i, j)+g.at(i+1, j)+g.at(i+1, j+1)+g.at(i, j+1))/4 >= 0.5
		if centre == tl {
			link(top, right)
			link(bottom, left)
		} else {
			link(left, top)
			link(right, bottom)
		}
	}
}

func writeLoop(d *strings.Builder, loop [][2]float64) {
	if len(loop) < 3 {
		return
	}
	for k, pt := range loop {
		cmd := "L"
		if k == 0 {
			cmd = "M"
		}
		fmt.Fprintf(d, "%s%s %s ", cmd, number(pt[0]), number(pt[1]))
	}
	d.WriteString("Z ")
}

func number(v float64) string {
	s := strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.1f", v), "0"), ".")
	if s == "-0" {
		return "0"
	}
	return s
}

// A closed loop is split at its first point and the point farthest from it; each half is simplified on its own.
func simplifyLoop(loop [][2]float64, tolerance float64) [][2]float64 {
	far, best := 0, -1.0
	for k, pt := range loop {
		if dist := math.Hypot(pt[0]-loop[0][0], pt[1]-loop[0][1]); dist > best {
			far, best = k, dist
		}
	}
	closed := append(append([][2]float64{}, loop...), loop[0])
	first := simplify(closed[:far+1], tolerance)
	second := simplify(closed[far:], tolerance)
	return append(first[:len(first)-1], second[:len(second)-1]...)
}

// Ramer-Douglas-Peucker.
func simplify(pts [][2]float64, tolerance float64) [][2]float64 {
	if len(pts) < 3 {
		return pts
	}
	a, c := pts[0], pts[len(pts)-1]
	index, worst := 0, 0.0
	for k := 1; k < len(pts)-1; k++ {
		if dist := segmentDistance(pts[k], a, c); dist > worst {
			index, worst = k, dist
		}
	}
	if worst <= tolerance {
		return [][2]float64{a, c}
	}
	left := simplify(pts[:index+1], tolerance)
	right := simplify(pts[index:], tolerance)
	return append(left[:len(left)-1], right...)
}

func segmentDistance(p, a, c [2]float64) float64 {
	dx, dy := c[0]-a[0], c[1]-a[1]
	length := dx*dx + dy*dy
	if length == 0 {
		return math.Hypot(p[0]-a[0], p[1]-a[1])
	}
	t := math.Max(0, math.Min(1, ((p[0]-a[0])*dx+(p[1]-a[1])*dy)/length))
	return math.Hypot(p[0]-a[0]-t*dx, p[1]-a[1]-t*dy)
}
