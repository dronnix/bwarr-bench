package main

import (
	"fmt"
	"image/color"
	"math"
	"sort"
	"strconv"
	"time"

	"gonum.org/v1/plot"
	"gonum.org/v1/plot/plotter"
	"gonum.org/v1/plot/vg"
	"gonum.org/v1/plot/vg/draw"

	"github.com/dronnix/bwarr-bench/benchmark"
)

const (
	// Graph styling constants
	lineWidth       = 2
	pointRadius     = 4
	colorMaxValue   = 255
	graphWidthInch  = 8
	graphHeightInch = 6

	// Graph labels
	xAxisLabel = "Dataset Size (thousands of elements)"

	// Unit conversions
	thousandDivisor = 1000.0
	bytesToKB       = 1024.0
	bytesToMB       = 1024.0 * 1024.0

	// Padding of a logarithmic Y axis, as factors of the lowest and highest value.
	logPadBelow = 1.5
	logPadAbove = 4
)

// seriesStyle is the colour and point glyph of one line on a graph.
type seriesStyle struct {
	color color.RGBA
	glyph draw.GlyphDrawer
}

// seriesStyles returns the styles assigned to Comparison.Series by index, so the first
// series (conventionally bwarr) is always blue circles and the second (btree) red boxes.
func seriesStyles() []seriesStyle {
	//nolint:mnd // RGB colour components
	return []seriesStyle{
		{color.RGBA{R: 0, G: 0, B: colorMaxValue, A: colorMaxValue}, draw.CircleGlyph{}}, // blue
		{color.RGBA{R: colorMaxValue, G: 0, B: 0, A: colorMaxValue}, draw.BoxGlyph{}},    // red
		{color.RGBA{R: 0, G: 150, B: 0, A: colorMaxValue}, draw.TriangleGlyph{}},         // green
		{color.RGBA{R: 148, G: 0, B: 211, A: colorMaxValue}, draw.PyramidGlyph{}},        // purple
		{color.RGBA{R: colorMaxValue, G: 140, B: 0, A: colorMaxValue}, draw.PlusGlyph{}}, // orange
		{color.RGBA{R: 0, G: 139, B: 139, A: colorMaxValue}, draw.CrossGlyph{}},          // teal
	}
}

// metric selects which Result field is plotted and how it is labelled.
// extract returns the plotted value and the downward/upward error-bar distances
// (both zero when the metric has no meaningful spread).
type metric struct {
	yLabel      string
	titleSuffix string
	logY        bool // Logarithmic Y axis: for values that differ by orders of magnitude between series
	extract     func(benchmark.Result) (value, errLow, errHigh float64)
}

// timeMetric plots mean time per operation with min..max error bars.
func timeMetric() metric {
	return metric{
		yLabel: "Time (milliseconds, mean; bars = min..max over repetitions)",
		extract: func(r benchmark.Result) (float64, float64, float64) {
			mean := durationToMillis(r.ExecTimePerOp)
			return mean, mean - durationToMillis(r.ExecTimeMin), durationToMillis(r.ExecTimeMax) - mean
		},
	}
}

// allocsMetric plots allocations per operation.
func allocsMetric() metric {
	return metric{
		yLabel:      "Allocations per Operation",
		titleSuffix: " (Allocations)",
		extract: func(r benchmark.Result) (float64, float64, float64) {
			return float64(r.AllocsPerOp), 0, 0
		},
	}
}

// bytesMetric plots allocated kilobytes per operation.
func bytesMetric() metric {
	return metric{
		yLabel:      "Allocated KB per Operation",
		titleSuffix: " (Bytes)",
		extract: func(r benchmark.Result) (float64, float64, float64) {
			return float64(r.AllocBytesPerOp) / bytesToKB, 0, 0
		},
	}
}

// heldMetric plots the total memory held by the data structure after the operation, in megabytes.
func heldMetric() metric {
	return metric{
		yLabel:      "Held Memory (MB)",
		titleSuffix: " (Held Memory)",
		extract: func(r benchmark.Result) (float64, float64, float64) {
			return float64(r.HeldBytesPerOp) / bytesToMB, 0, 0
		},
	}
}

// maxLatencyMetric plots the longest delay between two consecutive inserts, as the mean
// over repetitions with min..max error bars. The Y axis is logarithmic, because the two
// libraries differ by one to two orders of magnitude and the smaller one would be a flat
// line at zero on a linear axis.
func maxLatencyMetric() metric {
	return metric{
		yLabel: "Max insert latency (ms, log scale; mean, bars = min..max)",
		logY:   true,
		extract: func(r benchmark.Result) (float64, float64, float64) {
			mean := durationToMillis(r.MaxLatency)
			return mean, mean - durationToMillis(r.MaxLatencyMin), durationToMillis(r.MaxLatencyMax) - mean
		},
	}
}

// durationToMillis converts a duration to milliseconds as a float.
// Duration.Milliseconds() truncates to an integer, which turns sub-millisecond
// results (e.g. iteration over 100K elements) into 0 on the graph.
func durationToMillis(d time.Duration) float64 {
	return float64(d.Nanoseconds()) / float64(time.Millisecond)
}

// series holds the points of one line with their error-bar distances, sorted by X.
// It implements plotter.XYer and plotter.YErrorer.
type series struct {
	plotter.XYs

	errs plotter.YErrors
}

func (s series) YError(i int) (low, high float64) { return s.errs[i].Low, s.errs[i].High }

// hasErrors reports whether any point has a non-zero spread, i.e. error bars are worth drawing.
func (s series) hasErrors() bool {
	for _, e := range s.errs {
		if e.Low != 0 || e.High != 0 {
			return true
		}
	}
	return false
}

// log10Ticks marks an axis whose values are decimal logarithms: a tick labelled with
// the real value at every power of ten, and unlabelled minor ticks at 2x..9x between them.
type log10Ticks struct{}

func (log10Ticks) Ticks(minValue, maxValue float64) []plot.Tick {
	const (
		base       = 10
		firstMinor = 2
	)
	var ticks []plot.Tick
	for e := math.Floor(minValue); e <= maxValue; e++ {
		if e >= minValue {
			ticks = append(ticks, plot.Tick{Value: e, Label: strconv.FormatFloat(math.Pow(base, e), 'g', -1, 64)})
		}
		for m := float64(firstMinor); m < base; m++ {
			if v := e + math.Log10(m); v >= minValue && v <= maxValue {
				ticks = append(ticks, plot.Tick{Value: v, Label: ""})
			}
		}
	}
	return ticks
}

// log10 returns the series with every value, and the ends of its error bar, replaced by
// their decimal logarithm. All of them must be above zero (see allPositive).
func (s series) log10() series {
	out := series{XYs: make(plotter.XYs, len(s.XYs)), errs: make(plotter.YErrors, len(s.errs))}
	for i, xy := range s.XYs {
		y := math.Log10(xy.Y)
		out.XYs[i] = plotter.XY{X: xy.X, Y: y}
		out.errs[i].Low = y - math.Log10(xy.Y-s.errs[i].Low)
		out.errs[i].High = math.Log10(xy.Y+s.errs[i].High) - y
	}
	return out
}

// allPositive reports whether every point, with its downward error bar, is above zero.
func (s series) allPositive() bool {
	for i, xy := range s.XYs {
		if xy.Y-s.errs[i].Low <= 0 {
			return false
		}
	}
	return true
}

// newSeries extracts metric m for series index idx from every run, sorted by dataset size.
func newSeries(runs []benchmark.Run, idx int, m metric) series {
	order := make([]int, len(runs))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool { return runs[order[a]].ElementsToApply < runs[order[b]].ElementsToApply })

	s := series{XYs: make(plotter.XYs, 0, len(runs)), errs: make(plotter.YErrors, 0, len(runs))}
	for _, i := range order {
		run := &runs[i]
		value, errLow, errHigh := m.extract(run.Results[idx])
		s.XYs = append(s.XYs, plotter.XY{X: float64(run.ElementsToApply) / thousandDivisor, Y: value})
		// YErrors are distances from the point: Low goes down, High goes up.
		s.errs = append(s.errs, struct{ Low, High float64 }{Low: errLow, High: errHigh})
	}
	return s
}

// generateGraph creates a PNG graph with one line per Comparison.Series for the given metric.
func generateGraph(comparison *benchmark.Comparison, m metric, outputPath string) error {
	p := plot.New()
	styles := seriesStyles()

	p.Title.Text = "Benchmark Comparison: " + comparison.Name + m.titleSuffix
	p.X.Label.Text = xAxisLabel
	p.Y.Label.Text = m.yLabel
	if m.logY {
		// The values are plotted as their decimal logarithm on a linear axis, with ticks
		// labelled as powers of ten. plot.LogScale is not used: with it gonum places the
		// axis label by the arithmetic middle of the range and shrinks the plot to fit it.
		p.Y.Tick.Marker = log10Ticks{}
	}

	for idx, ser := range comparison.Series {
		style := styles[idx%len(styles)]
		data := newSeries(comparison.Runs, idx, m)
		if m.logY {
			if !data.allPositive() {
				return fmt.Errorf("%q has a value that is not above zero, which a log scale cannot show", ser.Name)
			}
			data = data.log10()
		}

		line, pts, err := plotter.NewLinePoints(data.XYs)
		if err != nil {
			return fmt.Errorf("creating line for %q: %w", ser.Name, err)
		}
		line.Color = style.color
		line.Width = vg.Points(lineWidth)
		pts.Shape = style.glyph
		pts.Color = style.color
		pts.Radius = vg.Points(pointRadius)
		p.Add(line, pts)

		if data.hasErrors() {
			bars, err := plotter.NewYErrorBars(data)
			if err != nil {
				return fmt.Errorf("creating error bars for %q: %w", ser.Name, err)
			}
			bars.Color = style.color
			p.Add(bars)
		}

		p.Legend.Add(ser.Name, line, pts)
	}
	p.Legend.Top = true
	p.Legend.Left = true
	if m.logY {
		// Room below the lowest point, and above the highest one for the legend.
		p.Y.Min -= math.Log10(logPadBelow)
		p.Y.Max += math.Log10(logPadAbove)
	}

	p.Add(plotter.NewGrid())

	err := p.Save(graphWidthInch*vg.Inch, graphHeightInch*vg.Inch, outputPath)
	if err != nil {
		return fmt.Errorf("saving plot: %w", err)
	}
	return nil
}
