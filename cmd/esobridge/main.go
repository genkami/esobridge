//go:build unix

// Command esobridge runs a guest program and serves it the Esobridge
// system-call protocol over its standard input and output.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/genkami/llm-lab/esobridge/host"
)

const version = "0.1.0"

const usage = `usage: esobridge run [flags] [--] <command> [args...]
       esobridge version

flags:
  --dir HOST[:GUEST[:ro]]   mount host directory HOST at guest path GUEST
                            (default /); ":ro" makes it read-only
  --allow-listen HOST:PORT  let the guest listen on a matching address
  --allow-dial HOST:PORT    let the guest connect to a matching address
                            ("*" matches any host or any port)
  --arg VALUE               pass an argument to the guest
  --env KEY=VALUE           expose an environment variable to the guest
  --trace                   log every call to standard error

Flags that take a value may be repeated.
`

// Exit codes of the runtime itself (see docs/SPEC.md).
const (
	exitRuntime     = 125
	exitCannotExec  = 126
	exitNotFound    = 127
	exitSignalBase  = 128
	terminateGrace  = 3 * time.Second
	drainAfterChild = time.Second
)

func main() { os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)) }

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitRuntime
	}
	switch args[0] {
	case "version":
		fmt.Fprintln(stdout, "esobridge", version)
		return 0
	case "run":
		return runGuest(args[1:], stdin, stdout, stderr)
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	}
	fmt.Fprintf(stderr, "esobridge: unknown command %q\n%s", args[0], usage)
	return exitRuntime
}

func runGuest(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	var (
		dirs, listens, dials, guestArgs, envs multiFlag
		trace                                 bool
	)
	fs := flag.NewFlagSet("esobridge run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usage) }
	fs.Var(&dirs, "dir", "")
	fs.Var(&listens, "allow-listen", "")
	fs.Var(&dials, "allow-dial", "")
	fs.Var(&guestArgs, "arg", "")
	fs.Var(&envs, "env", "")
	fs.BoolVar(&trace, "trace", false, "")
	if err := fs.Parse(args); err != nil {
		return exitRuntime
	}
	command := fs.Args()
	if len(command) == 0 {
		fmt.Fprint(stderr, "esobridge: no command given\n", usage)
		return exitRuntime
	}

	cfg := host.Config{
		AllowListen: listens,
		AllowDial:   dials,
		Args:        guestArgs,
		Env:         map[string]string{},
		Stdin:       stdin,
		Stdout:      stdout,
		Stderr:      stderr,
	}
	if trace {
		cfg.Trace = stderr
	}
	for _, d := range dirs {
		m, err := parseMount(d)
		if err != nil {
			fmt.Fprintln(stderr, "esobridge:", err)
			return exitRuntime
		}
		cfg.Mounts = append(cfg.Mounts, m)
	}
	for _, e := range envs {
		k, v, ok := strings.Cut(e, "=")
		if !ok || k == "" {
			fmt.Fprintf(stderr, "esobridge: invalid --env %q: want KEY=VALUE\n", e)
			return exitRuntime
		}
		cfg.Env[k] = v
	}
	h, err := host.New(cfg)
	if err != nil {
		fmt.Fprintln(stderr, "esobridge:", err)
		return exitRuntime
	}
	defer h.Close()

	// The guest's stdout carries requests and its stdin carries responses.
	reqR, reqW, err := blockingPipe()
	if err != nil {
		fmt.Fprintln(stderr, "esobridge:", err)
		return exitRuntime
	}
	respR, respW, err := blockingPipe()
	if err != nil {
		fmt.Fprintln(stderr, "esobridge:", err)
		return exitRuntime
	}
	defer reqR.Close()
	defer respW.Close()

	// Catch signals before the guest starts so that none slips through.
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	cmd := exec.Command(command[0], command[1:]...)
	cmd.Stdin = respR
	cmd.Stdout = reqW
	cmd.Stderr = stderr
	// The guest gets its own process group so that whatever it starts can
	// be stopped along with it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	err = cmd.Start()
	respR.Close()
	reqW.Close()
	if err != nil {
		fmt.Fprintln(stderr, "esobridge:", err)
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			return exitNotFound
		}
		return exitCannotExec
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	type served struct {
		res host.Result
		err error
	}
	serveCh := make(chan served, 1)
	go func() {
		res, err := h.Serve(ctx, reqR, respW)
		serveCh <- served{res, err}
	}()
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()

	// kill ends the guest immediately; terminate asks first.
	// One signal to the group can miss a child that a member is forking
	// at that moment, so kill repeats it until the group is empty.
	kill := func() {
		pgid := cmd.Process.Pid
		syscall.Kill(-pgid, syscall.SIGKILL)
		<-waitCh
		for deadline := time.Now().Add(terminateGrace); syscall.Kill(-pgid, 0) == nil && time.Now().Before(deadline); {
			syscall.Kill(-pgid, syscall.SIGKILL)
			time.Sleep(time.Millisecond)
		}
	}
	terminate := func() {
		syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		select {
		case <-waitCh:
		case <-time.After(terminateGrace):
			kill()
		}
	}
	onSignal := func(sig os.Signal) int {
		cancel()
		terminate()
		return exitSignalBase + int(sig.(syscall.Signal))
	}
	// finish turns the outcome of the session into an exit code. guestErr
	// is the guest's wait status if it has already exited.
	finish := func(s served, guestDone bool, guestErr error) int {
		switch {
		case s.err != nil && !errors.Is(s.err, context.Canceled):
			fmt.Fprintln(stderr, "esobridge:", s.err)
			if !guestDone {
				kill()
			}
			return exitRuntime
		case s.res.Exited:
			if !guestDone {
				// The guest should be on its way out; closing its
				// pipes tells it so if it is not.
				respW.Close()
				reqR.Close()
				select {
				case <-waitCh:
				case sig := <-sigCh:
					return onSignal(sig)
				case <-time.After(terminateGrace):
					kill()
				}
			}
			return int(s.res.Code)
		}
		if !guestDone {
			// The guest closed its end of the protocol; wait for it.
			respW.Close()
			select {
			case guestErr = <-waitCh:
			case sig := <-sigCh:
				return onSignal(sig)
			}
		}
		return guestExitCode(guestErr)
	}

	select {
	case sig := <-sigCh:
		return onSignal(sig)
	case s := <-serveCh:
		return finish(s, false, nil)
	case guestErr := <-waitCh:
		// The guest is gone. Requests it sent before exiting (an exit
		// call, typically) may still be in the pipe: let the session
		// drain them, but do not let a blocking call hold us up.
		select {
		case s := <-serveCh:
			return finish(s, true, guestErr)
		case <-time.After(drainAfterChild):
			cancel()
			return guestExitCode(guestErr)
		}
	}
}

// blockingPipe is os.Pipe without the runtime poller. os.Pipe puts its
// ends in non-blocking mode, so every read that has to wait for the guest
// becomes a failed read, a wait in the poller and a second read. The
// protocol is a strict request-response exchange in which the session
// goroutine waits on the guest at every call, so plain blocking reads and
// writes are cheaper. Close does not wait for a blocked read on such a
// file; the session ends when the guest's end is closed or the process
// exits.
func blockingPipe() (r, w *os.File, err error) {
	var p [2]int
	syscall.ForkLock.RLock() // keep the descriptors out of children until close-on-exec is set
	err = syscall.Pipe(p[:])
	if err == nil {
		syscall.CloseOnExec(p[0])
		syscall.CloseOnExec(p[1])
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, nil, os.NewSyscallError("pipe", err)
	}
	return os.NewFile(uintptr(p[0]), "|0"), os.NewFile(uintptr(p[1]), "|1"), nil
}

// parseMount parses HOST[:GUEST[:ro]].
func parseMount(spec string) (host.Mount, error) {
	parts := strings.Split(spec, ":")
	m := host.Mount{HostPath: parts[0], GuestPath: "/"}
	if len(parts) > 3 || parts[0] == "" {
		return m, fmt.Errorf("invalid --dir %q: want HOST[:GUEST[:ro]]", spec)
	}
	if len(parts) >= 2 {
		m.GuestPath = parts[1]
	}
	if len(parts) == 3 {
		switch parts[2] {
		case "ro":
			m.ReadOnly = true
		case "rw":
		default:
			return m, fmt.Errorf("invalid --dir %q: mode must be ro or rw", spec)
		}
	}
	return m, nil
}

func guestExitCode(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return exitSignalBase + int(ws.Signal())
		}
		return ee.ExitCode()
	}
	return exitRuntime
}
