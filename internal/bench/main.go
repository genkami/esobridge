// Command bench measures the demo HTTP servers under esobridge: the
// Brainfuck guest against the Go guest, serving the same generated files.
//
//	go run ./internal/bench run [flags]            # measure, print a table, write JSON
//	go run ./internal/bench compare before.json after.json
//
// Method and targets are described in docs/performance.md.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

const usage = `usage:
  bench run [flags]                    measure and write a JSON report
  bench compare BEFORE.json AFTER.json print two reports side by side
  bench show REPORT.json               print a report
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "run":
		err = runCmd(os.Args[2:])
	case "compare":
		if len(os.Args) != 4 {
			fmt.Fprint(os.Stderr, usage)
			os.Exit(2)
		}
		var before, after *Report
		if before, err = readJSON(os.Args[2]); err == nil {
			if after, err = readJSON(os.Args[3]); err == nil {
				printCompare(os.Stdout, before, after)
			}
		}
	case "show":
		if len(os.Args) != 3 {
			fmt.Fprint(os.Stderr, usage)
			os.Exit(2)
		}
		var r *Report
		if r, err = readJSON(os.Args[2]); err == nil {
			printReport(os.Stdout, r)
		}
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "bench:", err)
		os.Exit(1)
	}
}

func runCmd(args []string) error {
	fs := flag.NewFlagSet("bench run", flag.ExitOnError)
	out := fs.String("out", "bin/bench.json", "where to write the JSON report")
	bin := fs.String("bin", "bin", "directory holding esobridge, brainfuck, whitespace and httpd-go")
	bf := fs.String("bf", "examples/httpd/brainfuck/httpd.bf", "Brainfuck server program")
	ws := fs.String("ws", "examples/httpd/whitespace/httpd.ws", "Whitespace server program")
	siteBF := fs.String("site", "examples/site/site.bf", "site server program")
	siteWWW := fs.String("site-www", "examples/site/www", "static files of the demo site (its index.html is the sitepage fixture)")
	siteTemplate := fs.String("site-template", "examples/site/template", "template directory of the site server")
	siteData := fs.String("site-data", "bin/bench-data", "directory below which each site server start gets a fresh data directory")
	www := fs.String("www", "bin/bench-www", "directory the fixtures are written to and served from")
	servers := fs.String("servers", "brainfuck,go,site", "servers to measure: brainfuck, go, whitespace, site")
	fixtureNames := fs.String("fixtures", "small,page,large,sitepage,todo", "fixtures to request")
	concList := fs.String("concurrency", "1,8", "numbers of concurrent clients")
	trials := fs.Int("trials", 5, "trials per server and cell")
	trialDur := fs.Duration("duration", 2*time.Second, "length of one trial")
	warmup := fs.Duration("warmup", 500*time.Millisecond, "load before the trials of each cell, not measured")
	procs := fs.Int("procs", 1, "GOMAXPROCS of every server process (host and guest)")
	loadProcs := fs.Int("load-procs", 4, "GOMAXPROCS of the load generator")
	port := fs.Int("port", 18400, "first TCP port; server i listens on port+i")
	fs.Parse(args)

	runtime.GOMAXPROCS(*loadProcs)
	specs := map[string]ServerSpec{
		"brainfuck":  {Name: "brainfuck", Guest: []string{*bin + "/brainfuck", "run", *bf}},
		"go":         {Name: "go", Guest: []string{*bin + "/httpd-go"}},
		"whitespace": {Name: "whitespace", Guest: []string{*bin + "/whitespace", "run", *ws}},
		"site":       {Name: "site", Guest: []string{*bin + "/brainfuck", "run", *siteBF}, Site: true},
	}
	var chosen []ServerSpec
	for _, n := range strings.Split(*servers, ",") {
		s, ok := specs[n]
		if !ok {
			return fmt.Errorf("unknown server %q", n)
		}
		chosen = append(chosen, s)
	}
	sitePage, err := os.ReadFile(*siteWWW + "/index.html")
	if err != nil {
		return err
	}
	all := fixtures(sitePage)
	var fxs []*Fixture
	for _, n := range strings.Split(*fixtureNames, ",") {
		i := slices.IndexFunc(all, func(f *Fixture) bool { return f.Name == n })
		if i < 0 {
			return fmt.Errorf("unknown fixture %q", n)
		}
		fxs = append(fxs, all[i])
	}
	var concs []int
	for _, s := range strings.Split(*concList, ",") {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 {
			return fmt.Errorf("bad concurrency %q", s)
		}
		concs = append(concs, n)
	}
	if err := writeFixtures(*www, all); err != nil {
		return err
	}
	if err := os.RemoveAll(*siteData); err != nil {
		return err
	}
	site := siteDirs{template: *siteTemplate, data: *siteData}

	r := &Report{
		StartedAt: time.Now().UTC().Format(time.RFC3339),
		Env:       environment(),
		Params: Params{
			Trials: *trials, TrialSec: trialDur.Seconds(), WarmupSec: warmup.Seconds(),
			Concurrency: concs, ServerGOMAXPROCS: *procs, LoadGOMAXPROCS: *loadProcs,
			RequestBytes: len(browserRequest(all[1].Path)), MemSampleMs: 100,
		},
		Fixtures: fxs,
		Servers:  chosen,
	}
	printHeader(os.Stderr, r)
	startups := map[string][]float64{}
	esobridge := *bin + "/esobridge"
	for _, f := range fxs {
		for _, conc := range concs {
			cells, err := measureCell(esobridge, chosen, *www, site, *port, *procs, f, all[0], conc, *trials, *trialDur, *warmup, startups)
			if err != nil {
				return err
			}
			for _, c := range cells {
				fmt.Fprintf(os.Stderr, "%-6s c=%-2d %-10s %8.1f req/s  p50 %8.2f ms  p95 %8.2f ms  requests %6d  errors %d\n",
					c.Fixture, c.Concurrency, c.Server, c.RPSMedian, c.P50Ms, c.P95Ms, c.Requests, c.Errors)
			}
			r.Cells = append(r.Cells, cells...)
		}
	}
	for _, s := range chosen {
		r.Startup = append(r.Startup, StartupStat{Server: s.Name, SamplesMs: startups[s.Name], MedianMs: median(startups[s.Name])})
	}
	printReport(os.Stdout, r)
	if err := writeJSON(*out, r); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "wrote", *out)
	return nil
}

// measureCell starts every server fresh, records its startup time, warms
// it up and then runs the trials with the servers interleaved (A B A B ...,
// first server rotating), so that drift of the machine hits all of them
// alike. A dynamic fixture runs on the site servers only, after seeding
// the visitor it asks for.
func measureCell(esobridge string, specs []ServerSpec, www string, site siteDirs, port, procs int, f, probe *Fixture,
	conc, trials int, d, warmup time.Duration, startups map[string][]float64) ([]Cell, error) {
	if f.Dynamic {
		specs = slices.DeleteFunc(slices.Clone(specs), func(s ServerSpec) bool { return !s.Site })
	}
	var servers []*server
	defer func() {
		for _, s := range servers {
			s.stop()
		}
	}()
	var pids []int
	for i, spec := range specs {
		addr := "127.0.0.1:" + strconv.Itoa(port+i)
		start := time.Now()
		s, err := startServer(esobridge, spec, www, addr, procs, site)
		if err != nil {
			return nil, err
		}
		servers = append(servers, s)
		up, err := waitReady(addr, probe, start, 10*time.Second)
		if err != nil {
			return nil, fmt.Errorf("%w\n%s", err, s.stderr.String())
		}
		startups[spec.Name] = append(startups[spec.Name], float64(up)/float64(time.Millisecond))
		pids = append(pids, s.cmd.Process.Pid)
	}
	reqs := make([][]byte, len(servers))
	for i, s := range servers {
		reqs[i] = browserRequest(f.Path)
		if !f.Dynamic {
			continue
		}
		cookie, body, err := seedTodo(s.addr)
		if err != nil {
			return nil, err
		}
		if f.body != nil && !bytes.Equal(body, f.body) {
			return nil, fmt.Errorf("%s: the todo page differs between server starts", s.spec.Name)
		}
		f.setBody(body)
		reqs[i] = requestFor(f.Path, cookie)
	}
	mem := newMemSampler(pids, 100*time.Millisecond)
	for i, s := range servers {
		runTrial(s.addr, reqs[i], f.body, conc, warmup)
	}
	cells := make([]Cell, len(servers))
	for i, s := range servers {
		cells[i] = Cell{Server: s.spec.Name, Fixture: f.Name, Concurrency: conc}
	}
	for t := range trials {
		for k := range servers {
			i := (t + k) % len(servers)
			cells[i].Trials = append(cells[i].Trials, runTrial(servers[i].addr, reqs[i], f.body, conc, d))
		}
	}
	peaks := mem.finish()
	for i, s := range servers {
		select {
		case <-s.exited:
			return nil, fmt.Errorf("%s exited during the run\n%s", s.spec.Name, s.stderr.String())
		default:
		}
		cells[i].PeakHostKB = peaks[pids[i]].HostKB
		cells[i].PeakGuestKB = peaks[pids[i]].GuestKB
		cells[i].summarize()
	}
	return cells, nil
}

func environment() Env {
	e := Env{GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, NumCPU: runtime.NumCPU(), GoVersion: runtime.Version()}
	run := func(name string, args ...string) string {
		b, err := exec.Command(name, args...).Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
	e.Commit = run("git", "rev-parse", "--short", "HEAD")
	e.Dirty = run("git", "status", "--porcelain", "--", ".") != ""
	switch runtime.GOOS {
	case "darwin":
		e.CPU = run("sysctl", "-n", "machdep.cpu.brand_string")
		e.LoadAvg = run("sysctl", "-n", "vm.loadavg")
	case "linux":
		for _, l := range strings.Split(run("cat", "/proc/cpuinfo"), "\n") {
			if k, v, ok := strings.Cut(l, ":"); ok && strings.TrimSpace(k) == "model name" {
				e.CPU = strings.TrimSpace(v)
				break
			}
		}
		e.LoadAvg = run("cat", "/proc/loadavg")
	}
	return e
}
