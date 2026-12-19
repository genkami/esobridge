package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"text/tabwriter"
	"time"
)

// Report is the machine-readable result of one benchmark run.
type Report struct {
	StartedAt string        `json:"started_at"`
	Env       Env           `json:"env"`
	Params    Params        `json:"params"`
	Fixtures  []*Fixture    `json:"fixtures"`
	Servers   []ServerSpec  `json:"servers"`
	Startup   []StartupStat `json:"startup"`
	Cells     []Cell        `json:"cells"`
}

// Env describes the machine and the code that was measured.
type Env struct {
	GOOS      string `json:"goos"`
	GOARCH    string `json:"goarch"`
	CPU       string `json:"cpu"`
	NumCPU    int    `json:"num_cpu"`
	GoVersion string `json:"go_version"`
	Commit    string `json:"commit"`
	Dirty     bool   `json:"dirty"`
	LoadAvg   string `json:"load_avg_at_start"`
}

// Params are the fixed conditions of the run.
type Params struct {
	Trials           int     `json:"trials"`
	TrialSec         float64 `json:"trial_sec"`
	WarmupSec        float64 `json:"warmup_sec"`
	Concurrency      []int   `json:"concurrency"`
	ServerGOMAXPROCS int     `json:"server_gomaxprocs"`
	LoadGOMAXPROCS   int     `json:"load_gomaxprocs"`
	RequestBytes     int     `json:"request_bytes"` // size of the request for the page fixture
	MemSampleMs      int     `json:"mem_sample_ms"`
}

// StartupStat is the time from starting esobridge until the first verified
// response, once per server start.
type StartupStat struct {
	Server    string    `json:"server"`
	SamplesMs []float64 `json:"samples_ms"`
	MedianMs  float64   `json:"median_ms"`
}

// Cell is the steady-state result of one server, fixture and concurrency.
type Cell struct {
	Server      string  `json:"server"`
	Fixture     string  `json:"fixture"`
	Concurrency int     `json:"concurrency"`
	Trials      []Trial `json:"trials"`
	RPSMedian   float64 `json:"rps_median"`
	RPSMin      float64 `json:"rps_min"`
	RPSMax      float64 `json:"rps_max"`
	P50Ms       float64 `json:"p50_ms"` // over the requests of all trials
	P95Ms       float64 `json:"p95_ms"`
	Requests    int     `json:"requests"`
	Errors      int     `json:"errors"`
	ErrorRate   float64 `json:"error_rate"`
	PeakHostKB  int64   `json:"peak_host_rss_kb"`
	PeakGuestKB int64   `json:"peak_guest_rss_kb"`
}

func median(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := slices.Clone(xs)
	sort.Float64s(s)
	if len(s)%2 == 1 {
		return s[len(s)/2]
	}
	return (s[len(s)/2-1] + s[len(s)/2]) / 2
}

// summarize fills the aggregate fields of c from its trials.
func (c *Cell) summarize() {
	var rps []float64
	var lats []time.Duration
	for _, t := range c.Trials {
		rps = append(rps, t.RPS)
		c.Requests += t.Requests
		c.Errors += t.Errors
		lats = append(lats, t.latencies...)
	}
	c.RPSMedian = median(rps)
	c.RPSMin, c.RPSMax = slices.Min(rps), slices.Max(rps)
	c.P50Ms, c.P95Ms = percentileMs(lats, 50), percentileMs(lats, 95)
	if n := c.Requests + c.Errors; n > 0 {
		c.ErrorRate = float64(c.Errors) / float64(n)
	}
}

func writeJSON(path string, r *Report) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

func readJSON(path string) (*Report, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var r Report
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &r, nil
}

func printHeader(w io.Writer, r *Report) {
	e, p := r.Env, r.Params
	fmt.Fprintf(w, "commit %s (dirty=%v)  %s/%s  %s  %d CPUs  %s  load %s\n",
		e.Commit, e.Dirty, e.GOOS, e.GOARCH, e.CPU, e.NumCPU, e.GoVersion, e.LoadAvg)
	fmt.Fprintf(w, "trials %d x %.1fs after %.1fs warmup  concurrency %v  GOMAXPROCS server=%d load=%d  request %d bytes\n",
		p.Trials, p.TrialSec, p.WarmupSec, p.Concurrency, p.ServerGOMAXPROCS, p.LoadGOMAXPROCS, p.RequestBytes)
	for _, f := range r.Fixtures {
		if f.SHA256 == "" { // a dynamic fixture before its first response
			fmt.Fprintf(w, "fixture %-8s %-18s built by the server\n", f.Name, f.Path)
			continue
		}
		fmt.Fprintf(w, "fixture %-8s %-18s %8d bytes  sha256 %s\n", f.Name, f.Path, f.Size, f.SHA256[:16])
	}
}

func printReport(w io.Writer, r *Report) {
	printHeader(w, r)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(tw, "fixture\tconc\tserver\treq/s med\tmin\tmax\tp50 ms\tp95 ms\trequests\terrors\thost MB\tguest MB\t")
	for _, c := range r.Cells {
		fmt.Fprintf(tw, "%s\t%d\t%s\t%.1f\t%.1f\t%.1f\t%.2f\t%.2f\t%d\t%d\t%.1f\t%.1f\t\n",
			c.Fixture, c.Concurrency, c.Server, c.RPSMedian, c.RPSMin, c.RPSMax, c.P50Ms, c.P95Ms,
			c.Requests, c.Errors, float64(c.PeakHostKB)/1024, float64(c.PeakGuestKB)/1024)
	}
	tw.Flush()
	for _, s := range r.Startup {
		fmt.Fprintf(w, "startup %-10s median %.1f ms over %d starts\n", s.Server, s.MedianMs, len(s.SamplesMs))
	}
}

// printCompare prints before and after side by side for every cell the
// two reports share. The servers that did not change (the Go guest) act as
// a control for drift of the machine between the runs.
func printCompare(w io.Writer, before, after *Report) {
	fmt.Fprintln(w, "before:")
	printHeader(w, before)
	fmt.Fprintln(w, "after:")
	printHeader(w, after)
	type key struct {
		server, fixture string
		conc            int
	}
	old := map[key]Cell{}
	for _, c := range before.Cells {
		old[key{c.Server, c.Fixture, c.Concurrency}] = c
	}
	pct := func(b, a float64) string {
		if b == 0 {
			return "-"
		}
		return fmt.Sprintf("%+.0f%%", (a-b)/b*100)
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(tw, "fixture\tconc\tserver\treq/s before\tafter\tdelta\tp50 before\tafter\tp95 before\tafter\tdelta\terrors b/a\tguest MB b/a\t")
	for _, c := range after.Cells {
		b, ok := old[key{c.Server, c.Fixture, c.Concurrency}]
		if !ok {
			continue
		}
		fmt.Fprintf(tw, "%s\t%d\t%s\t%.1f\t%.1f\t%s\t%.2f\t%.2f\t%.2f\t%.2f\t%s\t%d/%d\t%.1f/%.1f\t\n",
			c.Fixture, c.Concurrency, c.Server, b.RPSMedian, c.RPSMedian, pct(b.RPSMedian, c.RPSMedian),
			b.P50Ms, c.P50Ms, b.P95Ms, c.P95Ms, pct(b.P95Ms, c.P95Ms), b.Errors, c.Errors,
			float64(b.PeakGuestKB)/1024, float64(c.PeakGuestKB)/1024)
	}
	tw.Flush()
	starts := map[string]float64{}
	for _, s := range before.Startup {
		starts[s.Server] = s.MedianMs
	}
	for _, s := range after.Startup {
		fmt.Fprintf(w, "startup %-10s %.1f ms -> %.1f ms\n", s.Server, starts[s.Server], s.MedianMs)
	}
}
