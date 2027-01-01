package benchmark

import (
	"flag"
	"math"
	"math/bits"
	"slices"
	"testing"
	"time"
)

// Names of the two libraries in series and sub-test labels.
const (
	nameBwarr = "bwarr"
	nameBtree = "btree"
)

func TestGenerateRandomDataset_Reproducibility(t *testing.T) {
	const count = 1000
	const seed = 42
	const maxValue = 10000

	// Generate dataset twice with same seed
	dataset1 := GenerateRandomDataset(count, seed, maxValue)
	dataset2 := GenerateRandomDataset(count, seed, maxValue)

	// Should be identical
	if len(dataset1) != len(dataset2) {
		t.Fatalf("Datasets have different lengths: %d vs %d", len(dataset1), len(dataset2))
	}

	for i := range dataset1 {
		if dataset1[i] != dataset2[i] {
			t.Errorf("Datasets differ at index %d: %d vs %d", i, dataset1[i], dataset2[i])
		}
	}
}

func TestGenerateRandomDataset_Count(t *testing.T) {
	tests := []struct {
		count int
	}{
		{0},
		{1},
		{100},
		{10000},
	}

	for _, tt := range tests {
		dataset := GenerateRandomDataset(tt.count, Seed, math.MaxInt64)
		if len(dataset) != tt.count {
			t.Errorf("GenerateRandomDataset(%d) returned %d elements", tt.count, len(dataset))
		}
	}
}

func TestGenerateRandomDataset_Range(t *testing.T) {
	const count = 1000
	const maxValue = 5000

	dataset := GenerateRandomDataset(count, Seed, maxValue)

	for i, v := range dataset {
		if v < 0 || v >= maxValue {
			t.Errorf("Value at index %d is out of range [0, %d): got %d", i, maxValue, v)
		}
	}
}

func TestGenerateRandomDataset_DifferentSeeds(t *testing.T) {
	const count = 1000
	const maxValue = 10000

	dataset1 := GenerateRandomDataset(count, 42, maxValue)
	dataset2 := GenerateRandomDataset(count, 43, maxValue)

	// Should be different (with high probability)
	identical := true
	for i := range dataset1 {
		if dataset1[i] != dataset2[i] {
			identical = false
			break
		}
	}

	if identical {
		t.Error("Datasets with different seeds are identical (highly unlikely)")
	}
}

func TestComparisonExecute(t *testing.T) {
	// Create a simple comparison with one run. 10K elements keeps each testing.Benchmark
	// run close to its 1s budget: with much smaller datasets the per-iteration
	// StopTimer/StartTimer calls (each a stop-the-world ReadMemStats) dominate wall time.
	const elements = 10_000
	comparison := Comparison{
		Name: "Test",
		Series: []Series{
			{Name: nameBwarr, Func: BenchBWArrInsert},
			{Name: nameBtree, Func: BenchBTreeInsert},
		},
		Runs: []Run{
			{
				Params: Params{
					ElementsToApply: elements,
					InitValues:      GenerateRandomDataset(elements, Seed, math.MaxInt64),
				},
			},
		},
		MeasureAllocs: true,
	}

	// Execute with 2 repetitions so the spread statistics are exercised
	comparison.Execute(2)

	// Verify results are populated, one per series
	run := comparison.Runs[0]
	if len(run.Results) != len(comparison.Series) {
		t.Fatalf("got %d results, want %d (one per series)", len(run.Results), len(comparison.Series))
	}

	for i, res := range run.Results {
		name := comparison.Series[i].Name

		if res.ExecTimePerOp == 0 {
			t.Errorf("%s: ExecTimePerOp is zero", name)
		}
		if len(res.Samples) != 2 {
			t.Errorf("%s: expected 2 samples, got %d", name, len(res.Samples))
		}
		if res.ExecTimeMin > res.ExecTimePerOp || res.ExecTimePerOp > res.ExecTimeMax {
			t.Errorf("%s: expected min <= mean <= max, got %v <= %v <= %v",
				name, res.ExecTimeMin, res.ExecTimePerOp, res.ExecTimeMax)
		}
		// Since we're measuring allocations, these should be non-zero
		if res.AllocsPerOp == 0 {
			t.Errorf("%s: AllocsPerOp is zero", name)
		}
		if res.AllocBytesPerOp == 0 {
			t.Errorf("%s: AllocBytesPerOp is zero", name)
		}
	}
}

// TestComparisonExecute_Datasets checks that Execute gives every run without values
// its own dataset while it is measured and only then, and leaves the caller's values alone.
func TestComparisonExecute_Datasets(t *testing.T) {
	oneBenchIteration(t)

	type seen struct {
		n     int
		first int64
	}
	var got []seen
	record := func(_ *testing.B, p Params) {
		if len(got) == 0 || got[len(got)-1].n != len(p.InitValues) {
			got = append(got, seen{len(p.InitValues), p.InitValues[0]})
		}
	}
	series := []Series{{Name: nameBwarr, Func: record}}

	t.Run("default random dataset", func(t *testing.T) {
		got = nil
		c := Comparison{Series: series, Runs: []Run{{Params: Params{ElementsToApply: 100}}, {Params: Params{ElementsToApply: 300}}}}
		c.Execute(1)

		want100 := GenerateRandomDataset(100, Seed, math.MaxInt64)
		want300 := GenerateRandomDataset(300, Seed, math.MaxInt64)
		if !slices.Equal(got, []seen{{100, want100[0]}, {300, want300[0]}}) {
			t.Errorf("benchmarks saw datasets %v, want the default random ones of 100 and 300 values", got)
		}
		for i, r := range c.Runs {
			if r.InitValues != nil {
				t.Errorf("run %d still holds its dataset after Execute", i)
			}
			if len(r.Results) != 1 {
				t.Errorf("run %d has %d results, want 1", i, len(r.Results))
			}
		}
	})

	t.Run("own generator", func(t *testing.T) {
		got = nil
		c := Comparison{Series: series, Dataset: GenerateDecreasingDataset, Runs: []Run{{Params: Params{ElementsToApply: 50}}}}
		c.Execute(1)
		if !slices.Equal(got, []seen{{50, 49}}) {
			t.Errorf("benchmarks saw datasets %v, want the decreasing one of 50 values", got)
		}
	})

	t.Run("values set by the caller are used and kept", func(t *testing.T) {
		got = nil
		c := Comparison{Series: series, Runs: []Run{{Params: Params{ElementsToApply: 2, InitValues: []int64{7, 8, 9}}}}}
		c.Execute(1)
		if !slices.Equal(got, []seen{{3, 7}}) {
			t.Errorf("benchmarks saw datasets %v, want the caller's 3 values", got)
		}
		if len(c.Runs[0].InitValues) != 3 {
			t.Errorf("the caller's values were dropped")
		}
	})
}

func TestAggregate(t *testing.T) {
	sample := func(ns int64, allocs, bytes uint64) testing.BenchmarkResult {
		return testing.BenchmarkResult{N: 1, T: time.Duration(ns), MemAllocs: allocs, MemBytes: bytes}
	}

	t.Run("empty", func(t *testing.T) {
		got := Aggregate(nil)
		if got.ExecTimePerOp != 0 || got.ExecTimeMin != 0 || got.ExecTimeMax != 0 || got.ExecTimeStdDev != 0 ||
			got.AllocsPerOp != 0 || got.AllocBytesPerOp != 0 || len(got.Samples) != 0 {
			t.Errorf("Aggregate(nil) = %+v, want zero Result", got)
		}
	})

	t.Run("single sample has zero spread", func(t *testing.T) {
		got := Aggregate([]testing.BenchmarkResult{sample(100, 3, 64)})
		if got.ExecTimePerOp != 100 || got.ExecTimeMin != 100 || got.ExecTimeMax != 100 || got.ExecTimeStdDev != 0 {
			t.Errorf("unexpected stats: %+v", got)
		}
		if got.AllocsPerOp != 3 || got.AllocBytesPerOp != 64 {
			t.Errorf("unexpected alloc stats: %+v", got)
		}
	})

	t.Run("mean min max stddev", func(t *testing.T) {
		// ns/op: 100, 200, 300 -> mean 200, sample stddev 100
		got := Aggregate([]testing.BenchmarkResult{
			sample(100, 1, 10),
			sample(200, 2, 20),
			sample(300, 3, 30),
		})
		if got.ExecTimePerOp != 200 {
			t.Errorf("mean = %v, want 200ns", got.ExecTimePerOp)
		}
		if got.ExecTimeMin != 100 || got.ExecTimeMax != 300 {
			t.Errorf("min/max = %v/%v, want 100ns/300ns", got.ExecTimeMin, got.ExecTimeMax)
		}
		if got.ExecTimeStdDev != 100 {
			t.Errorf("stddev = %v, want 100ns", got.ExecTimeStdDev)
		}
		if got.AllocsPerOp != 2 || got.AllocBytesPerOp != 20 {
			t.Errorf("alloc means = %d/%d, want 2/20", got.AllocsPerOp, got.AllocBytesPerOp)
		}
		if len(got.Samples) != 3 {
			t.Errorf("len(Samples) = %d, want 3", len(got.Samples))
		}
	})
}

func TestGenerateIncreasingDecreasingDataset(t *testing.T) {
	const n = 1000
	inc := GenerateIncreasingDataset(n)
	dec := GenerateDecreasingDataset(n)
	if len(inc) != n || len(dec) != n {
		t.Fatalf("lengths %d / %d, want %d", len(inc), len(dec), n)
	}
	for i := range n {
		if inc[i] != int64(i) {
			t.Fatalf("increasing[%d] = %d, want %d", i, inc[i], i)
		}
		if dec[i] != int64(n-1-i) {
			t.Fatalf("decreasing[%d] = %d, want %d", i, dec[i], n-1-i)
		}
	}
	if len(GenerateIncreasingDataset(0)) != 0 || len(GenerateDecreasingDataset(0)) != 0 {
		t.Fatal("zero count must give an empty dataset")
	}
}

func TestGenerateMixedDataset(t *testing.T) {
	const n = 300
	got := GenerateMixedDataset(n)
	if len(got) != n+n/3 {
		t.Fatalf("len = %d, want %d", len(got), n+n/3)
	}
	shared := GenerateRandomDataset(n, Seed, math.MaxInt64)
	if !slices.Equal(got[:n], shared) {
		t.Errorf("first %d values differ from the shared random dataset", n)
	}
}

func TestNewMixedWorkload(t *testing.T) {
	const n = 300
	params := Params{ElementsToApply: n, InitValues: GenerateMixedDataset(n)}
	b := &testing.B{}
	w := newMixedWorkload(b, params)

	if len(w.base) != n {
		t.Errorf("base len = %d, want %d", len(w.base), n)
	}
	for name, s := range map[string][]int64{"inserts": w.inserts, "gets": w.gets, "deletes": w.deletes} {
		if len(s) != n/3 {
			t.Errorf("%s len = %d, want %d", name, len(s), n/3)
		}
	}
	if len(w.ops) != n {
		t.Fatalf("ops len = %d, want %d", len(w.ops), n)
	}
	counts := map[mixedOp]int{}
	for _, op := range w.ops {
		counts[op]++
	}
	for _, kind := range []mixedOp{mixedInsert, mixedGet, mixedDelete} {
		if counts[kind] != n/3 {
			t.Errorf("op kind %d count = %d, want %d", kind, counts[kind], n/3)
		}
	}
	if slices.IsSorted(w.ops) {
		t.Error("ops are not shuffled")
	}

	// Get and delete keys: all from the base, no repeats, no overlap between the two.
	inBase := make(map[int64]bool, n)
	for _, k := range w.base {
		inBase[k] = true
	}
	seen := make(map[int64]bool, 2*n/3)
	for name, s := range map[string][]int64{"gets": w.gets, "deletes": w.deletes} {
		for _, k := range s {
			if !inBase[k] {
				t.Errorf("%s: key %d is not a base key", name, k)
			}
			if seen[k] {
				t.Errorf("%s: key %d is used twice", name, k)
			}
			seen[k] = true
		}
	}

	// They are sampled from all base keys, not taken from its start: the keys inserted
	// first all sit in bwarr's top segment, which would favour bwarr.
	fromLastThird := 0
	lastThird := make(map[int64]bool, n/3)
	for _, k := range w.base[n-n/3:] {
		lastThird[k] = true
	}
	for k := range seen {
		if lastThird[k] {
			fromLastThird++
		}
	}
	if fromLastThird < n/9 { // An even sample has about 2n/9 here; a prefix has 0
		t.Errorf("only %d of %d get/delete keys come from the last third of the base", fromLastThird, len(seen))
	}

	again := newMixedWorkload(b, params)
	if !slices.Equal(again.ops, w.ops) {
		t.Error("two workloads from the same params differ in op order")
	}
	if !slices.Equal(again.gets, w.gets) || !slices.Equal(again.deletes, w.deletes) {
		t.Error("two workloads from the same params differ in get or delete keys")
	}
}

// oneBenchIteration makes testing.Benchmark run a single iteration until the test ends,
// by setting the benchmark time to "1x". With the default of one second a test that
// only checks behaviour spends many seconds rebuilding the structure and running a
// full GC before every iteration.
func oneBenchIteration(t *testing.T) {
	t.Helper()
	const benchtime = "test.benchtime"
	old := flag.Lookup(benchtime).Value.String()
	err := flag.Set(benchtime, "1x")
	if err != nil {
		t.Fatalf("setting %s: %v", benchtime, err)
	}
	t.Cleanup(func() { _ = flag.Set(benchtime, old) }) // Restoring a value the flag itself printed
}

// TestMixedBenchesRun runs both mixed benchmark functions at a small size so that a
// Get miss (b.Fatalf inside the timed loop) would surface as a test failure.
// One iteration is enough for that.
func TestMixedBenchesRun(t *testing.T) {
	oneBenchIteration(t)

	const n = 3000
	params := Params{ElementsToApply: n, InitValues: GenerateMixedDataset(n)}
	for name, f := range map[string]Func{nameBwarr: BenchBWArrMixed, nameBtree: BenchBTreeMixed} {
		r := testing.Benchmark(func(b *testing.B) { f(b, params) }) //nolint:thelper // Test-side runner
		if r.N == 0 {
			t.Errorf("%s: benchmark did not run (N = 0)", name)
		}
	}
}

// TestBenchesReportHeldMemory checks that the insert and mixed benchmarks report how
// much memory the structure holds, and that the value is plausible: at least the
// payload itself (8 bytes per int64) and far below anything absurd.
func TestBenchesReportHeldMemory(t *testing.T) {
	oneBenchIteration(t)

	const n = 30000
	insert := Params{ElementsToApply: n, InitValues: GenerateRandomDataset(n, Seed, math.MaxInt64)}
	mixed := Params{ElementsToApply: n, InitValues: GenerateMixedDataset(n)}
	cases := []struct {
		name   string
		f      Func
		params Params
	}{
		{"bwarr insert", BenchBWArrInsert, insert},
		{"btree insert", BenchBTreeInsert, insert},
		{"bwarr replace-or-insert", BenchBWArrReplaceOrInsert, insert},
		{"bwarr mixed", BenchBWArrMixed, mixed},
		{"btree mixed", BenchBTreeMixed, mixed},
	}
	for _, c := range cases {
		r := testing.Benchmark(func(b *testing.B) { c.f(b, c.params) }) //nolint:thelper // Test-side runner
		held, ok := r.Extra[HeldBytesMetric]
		if !ok {
			t.Errorf("%s: %s is not reported", c.name, HeldBytesMetric)
			continue
		}
		if perElement := held / n; perElement < 8 || perElement > 64 {
			t.Errorf("%s: holds %.1f bytes per element, want between 8 and 64", c.name, perElement)
		}
	}
}

func TestAggregate_HeldBytes(t *testing.T) {
	sample := func(held float64) testing.BenchmarkResult {
		return testing.BenchmarkResult{N: 1, T: time.Millisecond, Extra: map[string]float64{HeldBytesMetric: held}} //nolint:exhaustruct // Only the fields under test
	}
	if got := Aggregate([]testing.BenchmarkResult{sample(100), sample(300)}).HeldBytesPerOp; got != 200 {
		t.Errorf("HeldBytesPerOp = %d, want the mean 200", got)
	}
	if got := Aggregate([]testing.BenchmarkResult{{N: 1, T: time.Millisecond}}).HeldBytesPerOp; got != 0 { //nolint:exhaustruct // No Extra on purpose
		t.Errorf("HeldBytesPerOp without the metric = %d, want 0", got)
	}
}

// TestLatencyMeter checks that a pass reports its longest delay between two ticks, and
// that the reported value is the median of the pass maxima.
func TestLatencyMeter(t *testing.T) {
	t.Run("a pass keeps its longest delay", func(t *testing.T) {
		const slow = 5 * time.Millisecond
		var l latencyMeter
		l.begin()
		l.tick()
		time.Sleep(slow) // The slow "insert": Sleep never returns early
		l.tick()
		l.tick()
		l.end()
		if len(l.maxima) != 1 || l.maxima[0] < slow {
			t.Errorf("pass maxima = %v, want one value of at least %v", l.maxima, slow)
		}
	})

	t.Run("begin resets the pass", func(t *testing.T) {
		var l latencyMeter
		l.begin()
		time.Sleep(time.Millisecond)
		l.tick()
		l.end()
		l.begin()
		l.end()
		if l.maxima[1] != 0 {
			t.Errorf("a pass without ticks has maximum %v, want 0", l.maxima[1])
		}
	})

	t.Run("median of the pass maxima", func(t *testing.T) {
		tests := []struct {
			maxima []time.Duration
			want   time.Duration
		}{
			{nil, 0},
			{[]time.Duration{7}, 7},
			{[]time.Duration{9, 1}, 5}, // Even count: the mean of the two middle values
			{[]time.Duration{8, 2, 900, 4}, 6},
			{[]time.Duration{5, 900, 3}, 5}, // One outlier does not move it
			{[]time.Duration{4, 1, 3, 2, 800}, 3},
		}
		for _, tt := range tests {
			l := latencyMeter{maxima: tt.maxima} //nolint:exhaustruct // Only the field under test
			if got := l.median(); got != tt.want {
				t.Errorf("median(%v) = %v, want %v", tt.maxima, got, tt.want)
			}
		}
	})
}

// TestBenchesReportMaxLatency checks that both latency benchmarks report the longest
// insert, and that it is plausible: longer than nothing, shorter than the whole build.
func TestBenchesReportMaxLatency(t *testing.T) {
	oneBenchIteration(t)

	const n = 30000
	params := Params{ElementsToApply: n, InitValues: GenerateRandomDataset(n, Seed, math.MaxInt64)}
	for name, f := range map[string]Func{nameBwarr: BenchBWArrInsertLatency, nameBtree: BenchBTreeInsertLatency} {
		r := testing.Benchmark(func(b *testing.B) { f(b, params) }) //nolint:thelper // Test-side runner
		lat, ok := r.Extra[MaxLatencyMetric]
		if !ok {
			t.Errorf("%s: metric %q is not reported", name, MaxLatencyMetric)
			continue
		}
		if lat <= 0 || lat >= float64(r.NsPerOp()) {
			t.Errorf("%s: max latency %v ns, want above 0 and below the whole build (%d ns)", name, lat, r.NsPerOp())
		}
	}
}

func TestAggregate_MaxLatency(t *testing.T) {
	sample := func(lat float64) testing.BenchmarkResult {
		return testing.BenchmarkResult{N: 1, T: time.Millisecond, Extra: map[string]float64{MaxLatencyMetric: lat}} //nolint:exhaustruct // Only the fields under test
	}
	got := Aggregate([]testing.BenchmarkResult{sample(100), sample(600), sample(200)})
	if got.MaxLatency != 300 || got.MaxLatencyMin != 100 || got.MaxLatencyMax != 600 {
		t.Errorf("max latency mean/min/max = %v/%v/%v, want 300ns/100ns/600ns", got.MaxLatency, got.MaxLatencyMin, got.MaxLatencyMax)
	}
	none := Aggregate([]testing.BenchmarkResult{{N: 1, T: time.Millisecond}}) //nolint:exhaustruct // No Extra on purpose
	if none.MaxLatency != 0 || none.MaxLatencyMin != 0 || none.MaxLatencyMax != 0 {
		t.Errorf("max latency without the metric = %v/%v/%v, want 0", none.MaxLatency, none.MaxLatencyMin, none.MaxLatencyMax)
	}
}

// TestMixedSizes guards the reason the mixed workload has its own sizes: n live keys
// plus n/3 inserted ones must stay below the next power of two, so bwarr does not have
// to allocate a new top segment during the run.
func TestMixedSizes(t *testing.T) {
	for _, n := range MixedSizes() {
		// A size divisible by three makes the workload exactly n operations.
		if n%mixedOpKinds != 0 {
			t.Errorf("size %d is not divisible by %d", n, mixedOpKinds)
		}
		next := 1 << bits.Len(uint(n))
		if peak := n + n/mixedOpKinds; peak >= next {
			t.Errorf("size %d: peak of %d used slots reaches the next power of two %d", n, peak, next)
		}
	}
}
