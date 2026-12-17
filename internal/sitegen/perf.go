package sitegen

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The performance page shows the reports of `make bench` that are kept in
// docs/perf: baseline.json (httpd.bf before the work of issue 0001),
// final.json (after it) and site.json (the site server).

// report is the part of a bench report (bench/report.go) the page uses.
type report struct {
	Env struct {
		CPU       string `json:"cpu"`
		NumCPU    int    `json:"num_cpu"`
		GOOS      string `json:"goos"`
		GoVersion string `json:"go_version"`
		Commit    string `json:"commit"`
	} `json:"env"`
	Params struct {
		Trials           int     `json:"trials"`
		TrialSec         float64 `json:"trial_sec"`
		Concurrency      []int   `json:"concurrency"`
		ServerGOMAXPROCS int     `json:"server_gomaxprocs"`
	} `json:"params"`
	Fixtures []struct {
		Name string `json:"name"`
		Path string `json:"path"`
		Size int    `json:"size"`
	} `json:"fixtures"`
	Startup []struct {
		Server   string  `json:"server"`
		MedianMs float64 `json:"median_ms"`
	} `json:"startup"`
	Cells []struct {
		Server      string  `json:"server"`
		Fixture     string  `json:"fixture"`
		Concurrency int     `json:"concurrency"`
		RPSMedian   float64 `json:"rps_median"`
		P95Ms       float64 `json:"p95_ms"`
		Errors      int     `json:"errors"`
		PeakGuestKB int64   `json:"peak_guest_rss_kb"`
	} `json:"cells"`
}

// Perf is what the performance page shows.
type Perf struct {
	Work Table  // httpd.bf before and after, and the Go guest
	Site *Table // the site server next to httpd.bf and the Go guest of the same run; nil without site.json
	Env  string
}

// Table is a table of measured values, one row per fixture, concurrency
// and metric.
type Table struct {
	Columns []string
	Rows    []Row
	Startup []string // one per column: median startup time
	Errors  []string // one per column: errors over all its cells
}

type Row struct {
	Fixture, Path string
	Size          int
	Concurrency   int
	Metric        string
	Values        []string
}

// Cell returns the value in column col of the row for fixture, concurrency
// and metric, for the headline numbers the pages quote.
func (t Table) Cell(fixture string, conc int, metric string, col int) (string, error) {
	for _, r := range t.Rows {
		if r.Fixture == fixture && r.Concurrency == conc && r.Metric == metric && col < len(r.Values) {
			return r.Values[col], nil
		}
	}
	return "", fmt.Errorf("perf: no %s of %s at concurrency %d in column %d", metric, fixture, conc, col)
}

// column picks the cells of one server of one report.
type column struct {
	title  string
	r      *report
	server string
}

func loadPerf(dir string) (*Perf, error) {
	read := func(name string) (*report, error) {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		var r report
		if err := json.Unmarshal(b, &r); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		return &r, nil
	}
	base, err := read("baseline.json")
	if err != nil {
		return nil, err
	}
	final, err := read("final.json")
	if err != nil {
		return nil, err
	}
	p := &Perf{Env: envText(final)}
	if p.Work, err = table(final, []column{
		{"httpd.bf before", base, "brainfuck"},
		{"httpd.bf after", final, "brainfuck"},
		{"Go guest", final, "go"},
	}); err != nil {
		return nil, err
	}
	site, err := read("site.json")
	if errors.Is(err, fs.ErrNotExist) {
		return p, nil
	}
	if err != nil {
		return nil, err
	}
	t, err := table(site, []column{
		{"site server (site.bf)", site, "site"},
		{"httpd.bf", site, "brainfuck"},
		{"Go guest", site, "go"},
	})
	if err != nil {
		return nil, err
	}
	p.Site = &t
	return p, nil
}

// table lays out the cells of the columns in the order of the fixtures
// and concurrencies of rows. A cell a server did not run is "—".
func table(rows *report, cols []column) (Table, error) {
	var t Table
	for _, c := range cols {
		t.Columns = append(t.Columns, c.title)
		start := "—"
		for _, s := range c.r.Startup {
			if s.Server == c.server {
				start = fmt.Sprintf("%.1f ms", s.MedianMs)
			}
		}
		t.Startup = append(t.Startup, start)
	}
	type key struct {
		server, fixture string
		conc            int
	}
	for _, f := range rows.Fixtures {
		for _, conc := range rows.Params.Concurrency {
			for _, metric := range []string{"req/s", "p95"} {
				row := Row{Fixture: f.Name, Path: f.Path, Size: f.Size, Concurrency: conc, Metric: metric}
				any := false
				for _, c := range cols {
					v := "—"
					for _, cell := range c.r.Cells {
						if (key{cell.Server, cell.Fixture, cell.Concurrency}) != (key{c.server, f.Name, conc}) {
							continue
						}
						any = true
						switch metric {
						case "req/s":
							v = thousands(cell.RPSMedian)
						case "p95":
							v = fmt.Sprintf("%.2f ms", cell.P95Ms)
						}
					}
					row.Values = append(row.Values, v)
				}
				if any {
					t.Rows = append(t.Rows, row)
				}
			}
		}
	}
	for _, c := range cols {
		errs := 0
		for _, cell := range c.r.Cells {
			if cell.Server == c.server {
				errs += cell.Errors
			}
		}
		t.Errors = append(t.Errors, strconv.Itoa(errs))
	}
	if len(t.Rows) == 0 {
		return t, errors.New("perf: no cells")
	}
	return t, nil
}

func envText(r *report) string {
	e, p := r.Env, r.Params
	return fmt.Sprintf("%s (%d cores), %s, %s. GOMAXPROCS=%d for the server, %d trials of %d s per cell",
		e.CPU, e.NumCPU, e.GOOS, e.GoVersion, p.ServerGOMAXPROCS, p.Trials, int(p.TrialSec))
}

// thousands formats a rate with one decimal and thousands separators.
func thousands(v float64) string {
	intPart, frac, _ := strings.Cut(fmt.Sprintf("%.1f", v), ".")
	return groupDigits(intPart) + "." + frac
}

// Count is a whole number that the pages print with thousands separators.
type Count int

func (c Count) String() string { return groupDigits(strconv.Itoa(int(c))) }

// groupDigits puts a comma between every three digits of a non-negative
// decimal integer.
func groupDigits(digits string) string {
	var b strings.Builder
	for i, c := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	return b.String()
}
