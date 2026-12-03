package public

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/HyperbolicLabs/torus/pkg/schema/v1alpha1"
)

// Result-page charts are drawn on the server as SVG: they need no script and
// nothing outside the page's CSP. charts.js only adds the hover readout.

// Chart geometry, in viewBox units.
const (
	chartW, chartH         = 720, 280
	padL, padR, padT, padB = 56, 118, 14, 36
	plotW, plotH           = chartW - padL - padR, chartH - padT - padB
	labelGap               = 13 // minimum vertical gap between end labels
	xTickEvery             = 4  // label every 4th doubling: 8 B, 128 B, 2 KiB, ...
)

// opSlot fixes each collective's series color, so an op looks the same on
// every page whatever else was run. Unknown ops share the muted slot 0.
var opSlot = map[string]int{"all_reduce": 1, "all_gather": 2, "reduce_scatter": 3, "alltoall": 4, "sendrecv": 5}

type tick struct {
	Pos   float64
	Label string
}

type chartSeries struct {
	Op     string
	Slot   int
	Path   string
	EndX   float64
	EndY   float64 // last point
	LabelY float64 // end label, nudged apart from its neighbours
	LabelX float64
}

type hit struct {
	X, W float64
	Mid  float64
	Tip  string // "8 MiB|all_reduce 479.6 GB/s|..."; charts.js splits on '|'
}

type chart struct {
	ID, Title, Desc string
	W, H            int
	PlotX, PlotY    float64
	PlotW, PlotH    float64
	PlotR, PlotB    float64 // right and bottom edges of the plot
	TickY, TickX    float64 // baseline of x tick labels; right edge of y tick labels
	XTicks, YTicks  []tick
	Series          []chartSeries
	Hits            []hit
}

// sizeCharts draws bus bandwidth and latency against message size for the
// runs that represent the submission (fabric runs on multi-node results).
func sizeCharts(runs []v1alpha1.NCCLRun, nodes int) []chart {
	scope := headlineScope(nodes)
	var use []v1alpha1.NCCLRun
	for _, r := range runs {
		if runScope(r) == scope && len(r.Rows) > 1 {
			use = append(use, r)
		}
	}
	if len(use) == 0 {
		return nil
	}
	slices.SortStableFunc(use, func(a, b v1alpha1.NCCLRun) int { return slotOrder(a.Op) - slotOrder(b.Op) })
	return []chart{
		build("busbw", "Bus bandwidth by message size",
			"Out-of-place bus bandwidth in GB/s against message size, one line per collective.",
			use, func(s v1alpha1.NCCLStat) float64 { return s.BusBW }, false, "GB/s"),
		build("latency", "Latency by message size",
			"Out-of-place time per operation in microseconds against message size, log scale, one line per collective.",
			use, func(s v1alpha1.NCCLStat) float64 { return s.TimeUS }, true, "µs"),
	}
}

func slotOrder(op string) int {
	if s, ok := opSlot[op]; ok {
		return s
	}
	return len(opSlot) + 1
}

func build(id, title, desc string, runs []v1alpha1.NCCLRun, val func(v1alpha1.NCCLStat) float64, logY bool, unit string) chart {
	c := chart{ID: id, Title: title, Desc: desc, W: chartW, H: chartH, PlotX: padL, PlotY: padT, PlotW: plotW, PlotH: plotH,
		PlotR: padL + plotW, PlotB: padT + plotH, TickY: padT + plotH + 22, TickX: padL - 10}

	// Domains.
	minS, maxS := int64(math.MaxInt64), int64(1)
	lo, hi := math.Inf(1), 0.0
	for _, r := range runs {
		for _, row := range r.Rows {
			if row.SizeBytes <= 0 {
				continue
			}
			// Both charts share the size axis, even where a value is 0.
			minS, maxS = min(minS, row.SizeBytes), max(maxS, row.SizeBytes)
			if v := val(row.OutOfPlace); v > 0 {
				lo, hi = min(lo, v), max(hi, v)
			}
		}
	}
	if hi == 0 || maxS <= minS {
		return c
	}
	x0, x1 := math.Log2(float64(minS)), math.Log2(float64(maxS))
	x := func(size int64) float64 { return padL + (math.Log2(float64(size))-x0)/(x1-x0)*plotW }

	var y func(float64) float64
	if logY {
		d0, d1 := math.Floor(math.Log10(lo)), math.Ceil(math.Log10(hi))
		if d1 == d0 {
			d1++
		}
		y = func(v float64) float64 { return padT + plotH - (math.Log10(v)-d0)/(d1-d0)*plotH }
		for d := d0; d <= d1; d++ {
			c.YTicks = append(c.YTicks, tick{y(math.Pow(10, d)), compact(math.Pow(10, d))})
		}
	} else {
		top, step := niceScale(hi)
		y = func(v float64) float64 { return padT + plotH - v/top*plotH }
		for v := 0.0; v <= top+step/2; v += step {
			c.YTicks = append(c.YTicks, tick{y(v), compact(v)})
		}
	}
	for e := int(math.Ceil(x0)); e <= int(x1); e++ {
		if (e-int(math.Ceil(x0)))%xTickEvery == 0 {
			c.XTicks = append(c.XTicks, tick{x(1 << e), shortBytes(1 << e)})
		}
	}

	// Series and the per-size readout.
	tips := map[int64][]string{}
	var sizes []int64
	for _, r := range runs {
		var b strings.Builder
		s := chartSeries{Op: r.Op, Slot: opSlot[r.Op]}
		for _, row := range r.Rows {
			v := val(row.OutOfPlace)
			if row.SizeBytes <= 0 || v < 0 || (logY && v == 0) {
				continue
			}
			px, py := x(row.SizeBytes), y(v)
			fmt.Fprintf(&b, "%s%.1f %.1f", map[bool]string{true: "M", false: " L"}[b.Len() == 0], px, py)
			s.EndX, s.EndY = px, py
			if _, ok := tips[row.SizeBytes]; !ok {
				sizes = append(sizes, row.SizeBytes)
			}
			tips[row.SizeBytes] = append(tips[row.SizeBytes], fmt.Sprintf("%s %s %s", r.Op, readout(v), unit))
		}
		if b.Len() > 0 {
			s.Path, s.LabelY, s.LabelX = b.String(), s.EndY, s.EndX+12
			c.Series = append(c.Series, s)
		}
	}
	spreadLabels(c.Series)

	slices.Sort(sizes)
	for i, sz := range sizes {
		mid := x(sz)
		left, right := float64(padL), float64(padL+plotW)
		if i > 0 {
			left = (x(sizes[i-1]) + mid) / 2
		}
		if i < len(sizes)-1 {
			right = (x(sizes[i+1]) + mid) / 2
		}
		c.Hits = append(c.Hits, hit{X: left, W: right - left, Mid: mid,
			Tip: humanBytes(sz) + "|" + strings.Join(tips[sz], "|")})
	}
	return c
}

// spreadLabels keeps end labels at least labelGap apart, top to bottom.
func spreadLabels(ss []chartSeries) {
	idx := make([]int, len(ss))
	for i := range idx {
		idx[i] = i
	}
	slices.SortFunc(idx, func(a, b int) int { return int(ss[a].LabelY - ss[b].LabelY) })
	for k := 1; k < len(idx); k++ {
		prev, cur := &ss[idx[k-1]], &ss[idx[k]]
		if cur.LabelY < prev.LabelY+labelGap {
			cur.LabelY = prev.LabelY + labelGap
		}
	}
}

// niceScale returns an axis top and step (1, 2 or 5 × 10^n) covering v in
// about five steps.
func niceScale(v float64) (top, step float64) {
	raw := v / 5
	mag := math.Pow(10, math.Floor(math.Log10(raw)))
	for _, m := range []float64{1, 2, 5, 10} {
		if step = m * mag; step >= raw {
			break
		}
	}
	return math.Ceil(v/step) * step, step
}

func compact(v float64) string {
	switch {
	case v >= 1e6:
		return fmt.Sprintf("%gM", v/1e6)
	case v >= 1e3:
		return fmt.Sprintf("%gk", v/1e3)
	}
	return fmt.Sprintf("%g", v)
}

func readout(v float64) string {
	if v >= 100 {
		return fmt.Sprintf("%.0f", v)
	}
	return fmt.Sprintf("%.3g", v)
}

// shortBytes labels a power-of-two size: "8 B", "128 KiB", "2 GiB".
func shortBytes(n int64) string { return strings.Replace(humanBytes(n), ".0 ", " ", 1) }

// sizeTable is a chart's data as a table: the accessible view of the same
// numbers.
type sizeTable struct {
	Caption string
	Ops     []string
	Rows    []sizeRow
}

type sizeRow struct {
	Size string
	Vals []string
}

func sizeTables(runs []v1alpha1.NCCLRun, nodes int) []sizeTable {
	scope := headlineScope(nodes)
	var use []v1alpha1.NCCLRun
	for _, r := range runs {
		if runScope(r) == scope && len(r.Rows) > 0 {
			use = append(use, r)
		}
	}
	slices.SortStableFunc(use, func(a, b v1alpha1.NCCLRun) int { return slotOrder(a.Op) - slotOrder(b.Op) })
	mk := func(caption string, val func(v1alpha1.NCCLStat) float64) sizeTable {
		t := sizeTable{Caption: caption}
		cells := map[int64][]string{}
		var sizes []int64
		for i, r := range use {
			t.Ops = append(t.Ops, r.Op)
			for _, row := range r.Rows {
				if _, ok := cells[row.SizeBytes]; !ok {
					sizes = append(sizes, row.SizeBytes)
					cells[row.SizeBytes] = make([]string, len(use))
				}
				cells[row.SizeBytes][i] = readout(val(row.OutOfPlace))
			}
		}
		slices.Sort(sizes)
		for _, s := range sizes {
			t.Rows = append(t.Rows, sizeRow{Size: humanBytes(s), Vals: cells[s]})
		}
		return t
	}
	return []sizeTable{
		mk("Out-of-place bus bandwidth, GB/s", func(s v1alpha1.NCCLStat) float64 { return s.BusBW }),
		mk("Out-of-place time per operation, µs", func(s v1alpha1.NCCLStat) float64 { return s.TimeUS }),
	}
}
