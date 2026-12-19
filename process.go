package codex

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"
)

// Options configure the local app-server process and its message handlers.
type Options struct {
	Binary   string    // defaults to codex on PATH
	Args     []string  // additional codex app-server flags
	Stderr   io.Writer // defaults to os.Stderr
	Handlers Handlers
}

// Start launches codex app-server over stdio and completes its initialization.
// Cancelling ctx terminates the child process. Close the client when finished.
func Start(ctx context.Context, params InitializeParams, opts *Options) (*Client, error) {
	if opts == nil {
		opts = &Options{}
	}
	binary := opts.Binary
	if binary == "" {
		binary = "codex"
	}
	args := append([]string{"app-server"}, opts.Args...)
	args = append(args, "--listen", "stdio://")
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Stderr = opts.Stderr
	if cmd.Stderr == nil {
		cmd.Stderr = os.Stderr
	}
	cmd.WaitDelay = time.Second

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("codex: open app-server stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("codex: open app-server stdout: %w", err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("codex: start app-server: %w", err)
	}
	conn := &processStream{ReadCloser: stdout, WriteCloser: stdin, process: cmd.Process, closed: make(chan struct{})}
	client := New(conn, opts.Handlers)
	stop := context.AfterFunc(ctx, func() { client.finish(ctx.Err()) })
	go func() {
		defer stop()
		<-client.Done()
		<-conn.closed
		_ = cmd.Wait()
	}()
	if _, err := client.Initialize(ctx, params); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("codex: initialize app-server: %w", err)
	}
	if err := client.Initialized(ctx); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("codex: send initialized: %w", err)
	}
	return client, nil
}

type processStream struct {
	io.ReadCloser
	io.WriteCloser
	process *os.Process
	closed  chan struct{}
}

func (s *processStream) Close() error {
	defer close(s.closed)
	return errors.Join(s.ReadCloser.Close(), s.WriteCloser.Close(), s.process.Kill())
}
