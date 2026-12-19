package main

import (
	"bufio"
	"bytes"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ServerSpec names a guest and how to start it under esobridge.
type ServerSpec struct {
	Name  string   `json:"name"`
	Guest []string `json:"guest"` // command line of the guest
	// Site marks the site server (examples/site/site.bf): the fixtures are
	// mounted at /www, next to its template and a fresh data directory.
	Site bool `json:"site,omitempty"`
}

// server is a running `esobridge run` with one guest.
type server struct {
	spec   ServerSpec
	addr   string
	cmd    *exec.Cmd
	stderr bytes.Buffer
	exited chan struct{}
}

// siteDirs are the extra directories of the site server.
type siteDirs struct {
	template string // mounted read-only at /template
	data     string // a fresh directory below it is mounted at /data
}

// startServer launches esobridge serving dir on addr. Every process of the
// server tree gets GOMAXPROCS=procs.
func startServer(esobridge string, spec ServerSpec, dir, addr string, procs int, site siteDirs) (*server, error) {
	args := []string{"run", "--dir", dir + ":/:ro"}
	if spec.Site {
		if err := os.MkdirAll(site.data, 0o755); err != nil {
			return nil, err
		}
		data, err := os.MkdirTemp(site.data, spec.Name)
		if err != nil {
			return nil, err
		}
		args = []string{"run", "--dir", dir + ":/www:ro", "--dir", site.template + ":/template:ro", "--dir", data + ":/data"}
	}
	args = append(args, "--allow-listen", addr, "--arg", addr, "--")
	args = append(args, spec.Guest...)
	s := &server{spec: spec, addr: addr, exited: make(chan struct{})}
	s.cmd = exec.Command(esobridge, args...)
	s.cmd.Env = append(os.Environ(), "GOMAXPROCS="+strconv.Itoa(procs))
	s.cmd.Stdout = nil // access log: /dev/null
	s.cmd.Stderr = &s.stderr
	if err := s.cmd.Start(); err != nil {
		return nil, err
	}
	go func() {
		s.cmd.Wait()
		close(s.exited)
	}()
	return s, nil
}

// stop asks esobridge to shut down (it forwards SIGTERM to the guest) and
// waits for it.
func (s *server) stop() {
	s.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-s.exited:
	case <-time.After(5 * time.Second):
		s.cmd.Process.Kill()
		<-s.exited
	}
}

// memSampler polls the resident set size of every server's esobridge
// process and of its guest (the child of that process) and keeps the
// peaks. It shells out to ps(1), which reports RSS the same way on Linux
// and macOS.
type memSampler struct {
	mu    sync.Mutex
	peaks map[int]*memPeak // by esobridge pid
	stop  chan struct{}
	done  chan struct{}
}

type memPeak struct{ HostKB, GuestKB int64 }

func newMemSampler(pids []int, every time.Duration) *memSampler {
	m := &memSampler{peaks: map[int]*memPeak{}, stop: make(chan struct{}), done: make(chan struct{})}
	for _, p := range pids {
		m.peaks[p] = &memPeak{}
	}
	go func() {
		defer close(m.done)
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			m.sample()
			select {
			case <-m.stop:
				return
			case <-t.C:
			}
		}
	}()
	return m
}

func (m *memSampler) sample() {
	out, err := exec.Command("ps", "-A", "-o", "pid=,ppid=,rss=").Output()
	if err != nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) != 3 {
			continue
		}
		pid, _ := strconv.Atoi(f[0])
		ppid, _ := strconv.Atoi(f[1])
		rss, _ := strconv.ParseInt(f[2], 10, 64)
		if p, ok := m.peaks[pid]; ok {
			p.HostKB = max(p.HostKB, rss)
		}
		if p, ok := m.peaks[ppid]; ok {
			p.GuestKB = max(p.GuestKB, rss)
		}
	}
}

// finish stops sampling and returns the peaks by esobridge pid.
func (m *memSampler) finish() map[int]memPeak {
	close(m.stop)
	<-m.done
	m.mu.Lock()
	defer m.mu.Unlock()
	res := map[int]memPeak{}
	for pid, p := range m.peaks {
		res[pid] = *p
	}
	return res
}
