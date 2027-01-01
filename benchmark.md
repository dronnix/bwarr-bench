# Benchmark Results

Performance comparison between [BWArr](https://github.com/dronnix/bwarr) and [Google BTree](https://github.com/google/btree) data structures across various operations.

**Test Environment:**
- Go 1.27.5
- BTree degree: 32
- Dataset sizes: 100K, 250K, 500K, 1M, 2M, 4M elements
- Random values: Full int64 range (math.MaxInt64)
- Repetitions: 5 per data point, bwarr and btree interleaved; graphs show the mean, error bars show min..max
- GC: a full `runtime.GC()` runs in every setup window right before timing starts. GC cycles caused by the timed operation's own allocations are included in its time
- Memory: "allocated bytes" counts every byte allocated during the timed operation, including bytes that were freed again. "Held memory" is the live heap the data structure occupies after the operation and a full GC: the memory your data really costs. It is measured for case 1 and for the mixed workload
- Max insert latency: the longest delay between two consecutive inserts while a structure grows from empty to N. It is measured in case 4, in a separate build with a clock read after every insert (about 10 ns per insert), and reported as `max-ns/insert`
- Datasets: each data point is measured with only its own dataset on the heap, so its GC behaviour does not depend on the other sizes or on which other comparisons are selected
- Raw per-repetition results: [results/benchmarks.txt](results/benchmarks.txt) (Go benchmark format, readable by `benchstat`)

---

## Write Operations

Insertion is split into several cases, because the two libraries do not offer the same
insert operations and a fair comparison depends on what the caller needs.

### Case 1: Insert, duplicates allowed

Measures the time to insert N unique random int64 values into an empty data structure,
one by one, using each library's plain insert. BWArr `Insert` is a true multiset insert:
it never searches for an existing element. BTree has no such operation, so it is measured
with `ReplaceOrInsert`, its only insert. On a dataset of unique values both end up doing
the same useful work, but the bwarr number here does **not** include a duplicate check.
Use this case if you do not care about duplicates (for example, storing event timestamps).

**What's measured:**
- Time per operation (milliseconds)
- Number of allocations per operation
- Bytes allocated per operation
- Memory held by the structure after all inserts (MB)

After the build bwarr holds 8.5 bytes per element (10.7 at 100K) and btree holds 13.2.
bwarr holds almost exactly what it allocated, because it never frees a segment. btree
allocates 19 bytes per element but keeps 13.2: the rest was allocated and freed again
during the build. The bwarr figure depends on N: it is between about 8 and 16 bytes per
element, lowest just below a power of two (as with these sizes) and highest at an exact
power of two.

**Setup:** Fresh empty data structure created for each iteration; a full GC runs before the timer restarts, so garbage from the previous iteration is not collected inside the timed section

![Time Performance](images/insert_unique_values.png)
![Allocations per Operation](images/insert_unique_values_allocs.png)
![Allocated Bytes per Operation (KB)](images/insert_unique_values_bytes.png)
![Held Memory (MB)](images/insert_unique_values_held.png)

---

### Case 2: ReplaceOrInsert, unique collection

Same dataset as case 1, but both sides call `ReplaceOrInsert`, so the collection is kept
unique (set semantics). This is the like-for-like comparison and the number a user who
replaces btree with bwarr will observe. The gap between the bwarr lines of case 1 and
case 2 is the cost of the extra search bwarr must do to detect duplicates.

**What's measured:** time, allocations, bytes (as in case 1)

![Time Performance](images/replaceorinsert_unique_collection.png)
![Allocations per Operation](images/replaceorinsert_unique_collection_allocs.png)
![Allocated Bytes per Operation (KB)](images/replaceorinsert_unique_collection_bytes.png)

---

### Case 3: Insert sorted sequences (increasing and decreasing)

Same operations as case 1 (bwarr `Insert` vs btree `ReplaceOrInsert`), but the keys
arrive already sorted: `0, 1, ..., N-1` (increasing, like timestamps or auto-increment
IDs) and `N-1, ..., 1, 0` (decreasing). Every new key lands after (or before) all
existing ones. Sorted input is favourable for both libraries. In the B-tree the insert
path stays in cache, and the increasing case never shifts items inside a node, while
the decreasing case shifts items at the front of a node on every insert. In bwarr the
merge does the same work in either order, but the branches in the merge loop become
perfectly predictable. In the results both libraries run about 4x faster than on
random keys, and bwarr's time is the same for increasing and decreasing input.

**What's measured:** time per operation (milliseconds)

**Setup:** as in case 1

![Increasing sequence](images/insert_increasing_sequence.png)
![Decreasing sequence](images/insert_decreasing_sequence.png)

---

### Case 4: Max latency of a single insert

Cases 1 to 3 report the time of the whole build, which is the amortized cost of an
insert. This case shows how uneven single inserts are. It runs the build of case 1
(bwarr `Insert` vs btree `ReplaceOrInsert`, unique random keys, both structures start
empty) and reports the longest delay between two consecutive inserts.

The two libraries differ a lot here. A bwarr insert is O(log N) amortized, but not in
the worst case. The insert that makes the number of elements a power of two merges all
existing segments into one new top segment, so this single call moves every element:
O(N). It also allocates that segment. A btree insert is O(log N) in the worst case: it
splits at most one node per tree level.

| N | bwarr | btree |
|---|---|---|
| 100K | 0.51 ms | 0.009 ms |
| 250K | 1.03 ms | 0.042 ms |
| 500K | 2.06 ms | 0.068 ms |
| 1M | 4.25 ms | 0.089 ms |
| 2M | 8.36 ms | 0.11 ms |
| 4M | 16.7 ms | 0.13 ms |

bwarr's longest insert doubles when N doubles. It is insert number 2^k, where 2^k is
the largest power of two not above N (number 2,097,152 for N = 4M), and it costs about
8 ns per element of the new top segment. Shorter spikes follow the same rule: insert
number i merges as many elements as the largest power of two that divides i. On the
way to 4M, inserts number 2^20 and 3 * 2^20 take about 8 ms each, the four odd
multiples of 2^19 about 4 ms each, and so on. The average stays at 81 ns per insert
(case 1), because long inserts are rare: only one insert in 1024 merges 1024 elements
or more.

btree's longest insert grows slowly with N, from 0.009 ms at 100K to 0.13 ms at 4M,
and it differs more between repetitions than bwarr's (0.10 to 0.17 ms at 4M). The
cause is the garbage collector, not the tree: the tree's own allocations start GC
cycles during the build, and a cycle delays single inserts. In separate checks the
longest inserts were at the same position in every pass, and they became 2 to 3 times
shorter when the process held about 60 MB of other live data, which makes GC cycles
rare.

Use this case if you have a latency budget per operation: with bwarr a single insert
can take as long as a merge of the whole collection.

**What's measured:** the longest delay between the ends of two consecutive inserts in
one build from empty to N (one pass), in milliseconds. The value of a repetition is the
median over its passes (more than 100 passes at 100K, 2 or 3 at 4M), so a rare hiccup of the
machine does not decide the result. GC is enabled, as in the other benchmarks

**Setup:** as in case 1. The total time of this build is not comparable with case 1,
because it includes one clock read per insert

The Y axis of the graph is logarithmic, because the two libraries differ by one to two
orders of magnitude.

![Max latency of a single insert](images/insert_max_latency.png)

---

## Read Operations

### Get All Values by Key

Measures the time to look up N values by their keys in a pre-populated data structure. The data structure is populated with all values before timing starts, then each value is retrieved by key.

**What's measured:**
- Time per operation (milliseconds)

**Setup:** Data structure pre-populated with all values, then a full GC, then timing starts

![Time Performance](images/get_all_values_by_key.png)

---

### Ordered Iteration Over All Values

Measures the time to iterate through all N values in sorted order. The data structure is pre-populated, and iteration yields values in ascending order.

**What's measured:**
- Time per operation (milliseconds)

**Setup:** Data structure pre-populated with all values, then a full GC, then timing starts

![Time Performance](images/ordered_iteration_over_all_values.png)

---

### Unordered Iteration Over All Values

Measures the time to iterate through all N values without ordering guarantees. BWArr has `UnorderedWalk` for this. BTree has no unordered walk, so its line is the ordered `Ascend` and is identical to the previous graph.

**What's measured:**
- Time per operation (milliseconds)

**Setup:** Data structure pre-populated with all values, then a full GC, then timing starts

![Time Performance](images/unordered_iteration_over_all_values.png)

---

## Delete Operations

### Delete All Values

Measures the time to delete N values from a pre-populated data structure. Each value is deleted one by one.

**What's measured:**
- Time per operation (milliseconds)

**Setup:** Data structure pre-populated with all values, then a full GC, then timing starts

![Time Performance](images/delete_all_values.png)

---

## Mixed Workload

### Insert, Get, Delete in ratio 1:1:1

Measures a mix of operations on a structure that is pre-populated with N random keys.
The workload applies N operations in total: N/3 inserts of new random keys, N/3 lookups
of existing keys and N/3 deletes of existing keys. The three kinds are interleaved in a
seeded random order, so the structure stays at about N elements the whole time. Every
lookup and every delete hits an existing key. These keys are a seeded random sample of
all pre-populated keys, so they do not depend on the order in which the keys were
inserted.

This benchmark uses its own dataset sizes: 150K, 300K, 600K, 1.2M, 2.4M and 4.8M
elements. The reason is explained with the memory results below.

The insert side follows case 1: bwarr uses its blind `Insert` (no duplicate check) and
btree uses `ReplaceOrInsert`, its only insert. The inserted keys are new, so both do
the same useful work.

In time bwarr is faster at every size, and its lead grows with N: 14% at 150K (14.3 vs
16.6 ms), 19% at 1.2M (146 vs 179 ms) and 29% at 4.8M (829 vs 1166 ms). bwarr's `Get`
is slower than btree's, but its faster `Insert` and `Delete` outweigh that.

In held memory the two are equal: after the run both hold about 14.2 bytes per element
(68 MB at 4.8M). For bwarr this is more than the 8.5 bytes per element it holds in
case 1, because of the dataset sizes: the sizes here sit a little above a power of two,
where bwarr holds the most per element, and the sizes of case 1 sit just below one,
where it holds the least.

During the run bwarr allocates nothing: all its segments already exist, and merges work
in place. btree makes about N/200 small node allocations (24K at 4.8M) totalling 7.5 MB.

The bwarr figures depend on N. bwarr deletes lazily: a deleted element keeps its slot
until half of its segment is deleted, so the number of used slots grows by up to N/3
during the run even though the number of live elements stays near N. If that number
reaches the next power of two, bwarr allocates one new top segment of that size, which
doubles the memory it holds. For example, at N = 4,000,000 that segment alone takes
34 MB (2^22 slots of 8 bytes plus the bit set that marks deleted slots), and bwarr then
holds 17 bytes per element. Each size in this benchmark sits a little above a power of
two, so N + N/3 stays below the next one and no new top segment is needed.

**What's measured:** time, allocations, allocated bytes and held memory (as in case 1),
where one operation is the whole sequence of N mixed operations

**Setup:** fresh data structure pre-populated with N keys for each iteration, then a full
GC, then timing starts

![Time Performance](images/mixed_insert_get_delete.png)
![Allocations per Operation](images/mixed_insert_get_delete_allocs.png)
![Allocated Bytes per Operation (KB)](images/mixed_insert_get_delete_bytes.png)
![Held Memory (MB)](images/mixed_insert_get_delete_held.png)

---

## Running Benchmarks

To regenerate these graphs:

```bash
make run
```

Graphs are automatically saved to the `images/` directory.

To run standard Go benchmarks:

```bash
make bench       # Full benchmarks (10s each)
make bench-quick # Quick benchmarks (1s each)
```
