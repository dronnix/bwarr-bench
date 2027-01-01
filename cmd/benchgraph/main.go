package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dronnix/bwarr-bench/benchmark"
)

const (
	// Dataset sizes for benchmarking
	size100K = 100_000
	size250K = 250_000
	size500K = 500_000
	size1M   = 1_000_000
	size2M   = 2_000_000
	size4M   = 4_000_000

	// defaultCount is the number of repetitions per data point. Each repetition is a
	// full testing.Benchmark run (about -test.benchtime of measured work), so the
	// total run time grows linearly with this value.
	defaultCount = 5

	// defaultResultsPath is where raw per-repetition results are written in Go
	// benchmark format, so they can be committed and analysed with benchstat.
	defaultResultsPath = "results/benchmarks.txt"

	// Legend names of the two libraries under comparison.
	seriesBwarr = "bwarr"
	seriesBtree = "btree"
	// btree has no multiset Insert; in the Insert cases it is measured with ReplaceOrInsert.
	seriesBtreeReplaceOrInsert = "btree (ReplaceOrInsert, doesn't support Insert)"
)

// standardSizes returns the dataset sizes every comparison is run at.
func standardSizes() []int {
	return []int{size100K, size250K, size500K, size1M, size2M, size4M}
}

func main() {
	// Register testing flags (e.g. -test.benchtime) so testing.Benchmark honours them.
	testing.Init()
	count := flag.Int("count", defaultCount, "number of repetitions per data point")
	resultsPath := flag.String("results", defaultResultsPath, "file for raw results in Go benchmark format (empty to skip)")
	benchPattern := flag.String("bench", "",
		"run only comparisons whose file name or title matches this regexp (case-insensitive, like go test -bench); empty runs all")
	list := flag.Bool("list", false, "print the available comparisons and exit")
	flag.Parse()

	all := buildComparisons()

	if *list {
		err := printComparisons(os.Stdout, all)
		if err != nil {
			log.Fatalf("Error: %v", err)
		}
		return
	}

	comparisons, err := selectComparisons(all, *benchPattern)
	if err != nil {
		log.Fatalf("Error: %v", err)
	}

	log.Printf("Running %d of %d comparisons (%d repetitions per point)...", len(comparisons), len(all), *count)

	// Execute the selected comparisons. Each one gets its datasets right before it runs
	// and gives them back right after, so it always runs with only its own data on the
	// heap. Datasets of other comparisons would enlarge the live heap and change when
	// the GC starts, and the results would depend on what else -bench selected.
	for i := range comparisons {
		comp := &comparisons[i]
		log.Printf("Executing %s...", comp.Name)
		attachRuns(comp)
		comp.Execute(*count)
		releaseDatasets(comp)
	}

	// Write raw results before drawing, so a failure in plotting does not lose the data.
	// Lines of comparisons that were not run this time are kept.
	if *resultsPath != "" {
		err := writeRawResults(*resultsPath, comparisons)
		if err != nil {
			log.Fatalf("Error writing raw results: %v", err)
		}
		log.Printf("Wrote raw results: %s", *resultsPath)
	}

	// Create images directory
	imagesDir := "images"
	err = os.MkdirAll(imagesDir, 0755) //nolint:mnd // Standard directory permissions
	if err != nil {
		log.Fatalf("Error creating images directory: %v", err)
	}

	// Generate graphs for all comparisons
	log.Println("Generating graphs...")
	graphCount := 0
	for i := range comparisons {
		comp := &comparisons[i]
		graphs := []struct {
			suffix string
			metric metric
		}{{"", primaryMetric(comp)}}
		if comp.MeasureAllocs {
			graphs = append(graphs,
				struct {
					suffix string
					metric metric
				}{"_allocs", allocsMetric()},
				struct {
					suffix string
					metric metric
				}{"_bytes", bytesMetric()},
			)
		}
		if comp.MeasureHeld {
			graphs = append(graphs, struct {
				suffix string
				metric metric
			}{"_held", heldMetric()})
		}

		for _, g := range graphs {
			path := filepath.Join(imagesDir, fileBase(comp)+g.suffix+".png")
			err := generateGraph(comp, g.metric, path)
			if err != nil {
				log.Fatalf("Error generating graph %s: %v", path, err)
			}
			log.Printf("Generated graph: %s", path)
			graphCount++
		}
	}

	log.Printf("Done! Generated %d graphs", graphCount)
}

// primaryMetric returns the metric of a comparison's main graph (the file without a
// suffix): the total time, or the max insert latency for a comparison that measures it.
func primaryMetric(comp *benchmark.Comparison) metric {
	if comp.MaxLatency {
		return maxLatencyMetric()
	}
	return timeMetric()
}

// attachRuns gives the comparison one Run per size: its own Sizes if it has them, the
// standard sizes otherwise. The values come from its own Dataset generator if it has
// one, and from the default random generator otherwise; that one is seeded, so every
// comparison that uses it gets identical values.
func attachRuns(comp *benchmark.Comparison) {
	sizes := comp.Sizes
	if sizes == nil {
		sizes = standardSizes()
	}
	runs := make([]benchmark.Run, 0, len(sizes))
	for _, n := range sizes {
		var values []int64
		if comp.Dataset != nil {
			values = comp.Dataset(n)
		} else {
			values = benchmark.GenerateRandomDataset(n, benchmark.Seed, math.MaxInt64)
		}
		runs = append(runs, benchmark.Run{Params: benchmark.Params{
			ElementsToApply: n,
			InitValues:      values,
		}})
	}
	comp.Runs = runs
}

// releaseDatasets drops the datasets of a finished comparison and collects them. The
// runs keep their sizes and results, which is all that the results file and the graphs
// need.
func releaseDatasets(comp *benchmark.Comparison) {
	for i := range comp.Runs {
		comp.Runs[i].InitValues = nil
	}
	runtime.GC()
}

// buildComparisons defines every graph the tool produces. It returns metadata only;
// datasets are attached later by attachRuns, one comparison at a time.
func buildComparisons() []benchmark.Comparison {
	return []benchmark.Comparison{
		{
			Name: "Insert (duplicates allowed)",
			// Kept as insert_unique_values: the dataset is unique values and external
			// READMEs link to this file name.
			FileName: "insert_unique_values",
			Series: []benchmark.Series{
				{Name: seriesBwarr, Func: benchmark.BenchBWArrInsert},
				{Name: seriesBtreeReplaceOrInsert, Func: benchmark.BenchBTreeInsert},
			},
			MeasureAllocs: true,
			MeasureHeld:   true,
		},
		{
			Name: "ReplaceOrInsert (unique collection)",
			Series: []benchmark.Series{
				{Name: seriesBwarr, Func: benchmark.BenchBWArrReplaceOrInsert},
				{Name: seriesBtree, Func: benchmark.BenchBTreeInsert},
			},
			MeasureAllocs: true,
		},
		{
			Name:    "Insert increasing sequence",
			Dataset: benchmark.GenerateIncreasingDataset,
			Series: []benchmark.Series{
				{Name: seriesBwarr, Func: benchmark.BenchBWArrInsert},
				{Name: seriesBtreeReplaceOrInsert, Func: benchmark.BenchBTreeInsert},
			},
		},
		{
			Name:    "Insert decreasing sequence",
			Dataset: benchmark.GenerateDecreasingDataset,
			Series: []benchmark.Series{
				{Name: seriesBwarr, Func: benchmark.BenchBWArrInsert},
				{Name: seriesBtreeReplaceOrInsert, Func: benchmark.BenchBTreeInsert},
			},
		},
		{
			// The same build as "Insert (duplicates allowed)", but the graph shows the
			// longest single insert instead of the total time.
			Name:     "Insert: max latency of a single insert",
			FileName: "insert_max_latency",
			Series: []benchmark.Series{
				{Name: seriesBwarr, Func: benchmark.BenchBWArrInsertLatency},
				{Name: seriesBtreeReplaceOrInsert, Func: benchmark.BenchBTreeInsertLatency},
			},
			MaxLatency: true,
		},
		{
			Name: "Get all values by key",
			Series: []benchmark.Series{
				{Name: seriesBwarr, Func: benchmark.BenchBWArrGet},
				{Name: seriesBtree, Func: benchmark.BenchBTreeGet},
			},
		},
		{
			Name: "Ordered iteration over all values",
			Series: []benchmark.Series{
				{Name: seriesBwarr, Func: benchmark.BenchBWArrOrderedIterate},
				{Name: seriesBtree, Func: benchmark.BenchBTreeOrderedIterate},
			},
		},
		{
			Name: "Unordered iteration over all values",
			Series: []benchmark.Series{
				{Name: "bwarr (UnorderedWalk)", Func: benchmark.BenchBWArrUnorderedIterate},
				{Name: "btree (Ascend, no unordered walk)", Func: benchmark.BenchBTreeOrderedIterate},
			},
		},
		{
			Name: "Delete all values",
			Series: []benchmark.Series{
				{Name: seriesBwarr, Func: benchmark.BenchBWArrDelete},
				{Name: seriesBtree, Func: benchmark.BenchBTreeDelete},
			},
		},
		{
			Name:     "Mixed workload: Insert, Get, Delete (1:1:1)",
			FileName: "mixed_insert_get_delete",
			Dataset:  benchmark.GenerateMixedDataset,
			Sizes:    benchmark.MixedSizes(),
			Series: []benchmark.Series{
				{Name: seriesBwarr, Func: benchmark.BenchBWArrMixed},
				{Name: seriesBtreeReplaceOrInsert, Func: benchmark.BenchBTreeMixed},
			},
			MeasureAllocs: true,
			MeasureHeld:   true,
		},
	}
}

// printComparisons lists every comparison as "<file name>\t<title>", one per line.
func printComparisons(w io.Writer, comparisons []benchmark.Comparison) error {
	for i := range comparisons {
		_, err := fmt.Fprintf(w, "%s\t%s\n", fileBase(&comparisons[i]), comparisons[i].Name)
		if err != nil {
			return fmt.Errorf("listing comparisons: %w", err)
		}
	}
	return nil
}

// selectComparisons returns the comparisons whose file name or title matches pattern,
// a case-insensitive regular expression in the spirit of `go test -bench`. An empty
// pattern selects everything. It is an error if nothing matches.
func selectComparisons(all []benchmark.Comparison, pattern string) ([]benchmark.Comparison, error) {
	if pattern == "" {
		return all, nil
	}
	re, err := regexp.Compile("(?i)" + pattern)
	if err != nil {
		return nil, fmt.Errorf("invalid -bench pattern %q: %w", pattern, err)
	}

	var selected []benchmark.Comparison
	for i := range all {
		c := &all[i]
		if re.MatchString(fileBase(c)) || re.MatchString(c.Name) {
			selected = append(selected, *c)
		}
	}
	if len(selected) == 0 {
		names := make([]string, 0, len(all))
		for i := range all {
			names = append(names, fileBase(&all[i]))
		}
		return nil, fmt.Errorf("no comparison matches -bench %q; available: %s", pattern, strings.Join(names, ", "))
	}
	return selected, nil
}

// fileBase returns the base name for a comparison's output files.
func fileBase(comp *benchmark.Comparison) string {
	if comp.FileName != "" {
		return comp.FileName
	}
	return sanitizeFilename(comp.Name)
}

// sanitizeFilename converts a comparison name to a valid filename
// Example: "Insert Performance" → "insert_performance"
func sanitizeFilename(name string) string {
	// Convert to lowercase
	name = strings.ToLower(name)
	// Replace spaces with underscores
	name = strings.ReplaceAll(name, " ", "_")
	// Remove special characters (keep only alphanumeric and underscores)
	var result strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			result.WriteRune(r)
		}
	}
	return result.String()
}

// writeRawResults writes every repetition of every run in the standard Go benchmark
// output format, which benchstat and similar tools can read. One line per repetition:
//
//	Benchmarkinsert_unique_values/bwarr/100K-18   16   70000344 ns/op   8528439 B/op   127 allocs/op
//
// If the file already exists, result lines of comparisons that are not in this run are
// kept, so running a subset with -bench does not discard the other comparisons' data.
// Kept lines are only valid under the same header (OS, architecture, Go version, btree
// degree); if the existing file was produced in a different environment the merge is
// refused, because benchstat would attribute the old lines to the new environment.
func writeRawResults(path string, comparisons []benchmark.Comparison) error {
	err := os.MkdirAll(filepath.Dir(path), 0755) //nolint:mnd // Standard directory permissions
	if err != nil {
		return fmt.Errorf("creating results directory: %w", err)
	}

	kept, oldHeader, err := readOtherResults(path, comparisons)
	if err != nil {
		return err
	}
	if len(kept) > 0 && !slices.Equal(oldHeader, resultsHeader()) {
		return fmt.Errorf("%s holds results from a different environment (%s) than this one (%s); "+
			"delete the file or run all comparisons", path, strings.Join(oldHeader, ", "), strings.Join(resultsHeader(), ", "))
	}

	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("creating results file: %w", err)
	}

	err = formatRawResults(f, kept, comparisons)
	if err != nil {
		_ = f.Close()
		return err
	}
	err = f.Close()
	if err != nil {
		return fmt.Errorf("closing results file: %w", err)
	}
	return nil
}

// resultsHeader returns the configuration lines written at the top of the results file.
// benchstat treats "key: value" lines as configuration of the results that follow.
func resultsHeader() []string {
	return []string{
		"goos: " + runtime.GOOS,
		"goarch: " + runtime.GOARCH,
		"goversion: " + runtime.Version(),
		fmt.Sprintf("btree-degree: %d", benchmark.BTreeDegree),
	}
}

// readOtherResults returns the result lines of an existing results file that do not
// belong to any of the given comparisons, together with the file's header lines.
// A missing file yields no lines and no error.
func readOtherResults(path string, comparisons []benchmark.Comparison) (kept, header []string, err error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("opening existing results file: %w", err)
	}
	defer func() { _ = f.Close() }() // read-only file: a close error is not actionable

	prefixes := make([]string, 0, len(comparisons))
	for i := range comparisons {
		prefixes = append(prefixes, "Benchmark"+fileBase(&comparisons[i])+"/")
	}

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "Benchmark"):
			if !belongsTo(line, prefixes) {
				kept = append(kept, line)
			}
		case strings.Contains(line, ": "):
			header = append(header, line)
		}
	}
	err = sc.Err()
	if err != nil {
		return nil, nil, fmt.Errorf("reading existing results file: %w", err)
	}
	return kept, header, nil
}

// belongsTo reports whether a result line starts with one of the comparison prefixes.
func belongsTo(line string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(line, p) {
			return true
		}
	}
	return false
}

// sizeLabel names a dataset size in benchmark names. A whole number of thousands is
// written as "<n>K" (100000 -> "100K"). Any other size is written as the exact count, so
// two different sizes never get the same label and benchstat does not mix their results.
func sizeLabel(n int) string {
	const thousand = 1000
	if n%thousand == 0 {
		return fmt.Sprintf("%dK", n/thousand)
	}
	return strconv.Itoa(n)
}

// formatRawResults is the io.Writer-based core of writeRawResults, split out for testing.
// keptLines are written verbatim after the header, before the new results.
func formatRawResults(w io.Writer, keptLines []string, comparisons []benchmark.Comparison) error {
	// Header lines in "key: value" form are treated as configuration by benchstat.
	_, err := fmt.Fprintln(w, strings.Join(resultsHeader(), "\n"))
	if err != nil {
		return fmt.Errorf("writing header: %w", err)
	}
	for _, line := range keptLines {
		_, err = fmt.Fprintln(w, line)
		if err != nil {
			return fmt.Errorf("writing kept line: %w", err)
		}
	}

	procs := runtime.GOMAXPROCS(0)
	for ci := range comparisons {
		comp := &comparisons[ci]
		name := "Benchmark" + fileBase(comp)
		for ri := range comp.Runs {
			run := &comp.Runs[ri]
			size := sizeLabel(run.ElementsToApply)
			for si, ser := range comp.Series {
				if si >= len(run.Results) {
					break
				}
				for _, s := range run.Results[si].Samples {
					_, err = fmt.Fprintf(w, "%s/%s/%s-%d\t%s\t%s\n",
						name, sanitizeFilename(ser.Name), size, procs, s.String(), s.MemString())
					if err != nil {
						return fmt.Errorf("writing result line: %w", err)
					}
				}
			}
		}
	}
	return nil
}
