package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

type Runner interface {
	RunStream(ctx context.Context, cmd string, onLine func(string)) error
	RunBytes(ctx context.Context, cmd string) ([]byte, error)
	RunToFile(ctx context.Context, cmd, path string) error
	Close() error
}

type localRunner struct{}

func shellCommand(ctx context.Context, cmd string) *exec.Cmd {
	return exec.CommandContext(ctx, localShell(), "-c", cmd)
}

var (
	localShellOnce sync.Once
	localShellPath string
)

// localShell finds a POSIX shell for local mode. Linux and macOS use bash or sh;
// Windows needs Git Bash (or WITCHMAIL_SHELL pointing to a POSIX shell).
func localShell() string {
	localShellOnce.Do(func() {
		if override := os.Getenv("WITCHMAIL_SHELL"); override != "" {
			localShellPath = override
			return
		}
		candidates := []string{"bash", "/bin/bash", "/usr/bin/bash", "/usr/local/bin/bash", "/opt/homebrew/bin/bash"}
		if runtime.GOOS == "windows" {
			candidates = append(candidates,
				`C:\Program Files\Git\bin\bash.exe`,
				`C:\Program Files\Git\usr\bin\bash.exe`)
		}
		for _, candidate := range candidates {
			if path, err := exec.LookPath(candidate); err == nil {
				localShellPath = path
				return
			}
		}
		for _, candidate := range []string{"sh", "/bin/sh"} {
			if path, err := exec.LookPath(candidate); err == nil {
				localShellPath = path
				return
			}
		}
		localShellPath = "sh"
	})
	return localShellPath
}

func (l *localRunner) RunStream(ctx context.Context, cmd string, onLine func(string)) error {
	c := shellCommand(ctx, cmd)
	stdout, err := c.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := c.StderrPipe()
	if err != nil {
		return err
	}
	if err := c.Start(); err != nil {
		return err
	}
	var wg sync.WaitGroup
	read := func(r io.Reader) {
		defer wg.Done()
		s := bufio.NewScanner(r)
		s.Buffer(make([]byte, 64*1024), 1024*1024)
		for s.Scan() {
			onLine(s.Text())
		}
	}
	wg.Add(2)
	go read(stdout)
	go read(stderr)
	wg.Wait()
	return c.Wait()
}

func (l *localRunner) RunBytes(ctx context.Context, cmd string) ([]byte, error) {
	c := shellCommand(ctx, cmd)
	var buf strings.Builder
	c.Stdout = &buf
	c.Stderr = os.Stderr
	err := c.Run()
	return []byte(buf.String()), err
}

func (l *localRunner) RunToFile(ctx context.Context, cmd, path string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	c := shellCommand(ctx, cmd)
	c.Stdout = f
	c.Stderr = os.Stderr
	return c.Run()
}

func (l *localRunner) Close() error { return nil }

type sshRunner struct {
	client *ssh.Client
}

func newRunner(t Target) (Runner, error) {
	if strings.EqualFold(t.Mode, "local") || strings.EqualFold(t.Host, "localhost") && t.Mode == "" {
		return &localRunner{}, nil
	}

	var auths []ssh.AuthMethod
	if t.Password != "" {
		auths = append(auths, ssh.Password(t.Password))
	}
	if t.KeyPath != "" {
		key, err := os.ReadFile(t.KeyPath)
		if err != nil {
			return nil, fmt.Errorf("read key: %w", err)
		}
		signer, err := ssh.ParsePrivateKey(key)
		if err != nil {
			return nil, fmt.Errorf("parse key: %w", err)
		}
		auths = append(auths, ssh.PublicKeys(signer))
	}
	if len(auths) == 0 {
		return nil, fmt.Errorf("no password or key configured")
	}

	port := t.Port
	if port == 0 {
		port = 22
	}
	conf := &ssh.ClientConfig{
		User:            t.User,
		Auth:            auths,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), // local operator tool
		Timeout:         10 * time.Second,
	}
	client, err := ssh.Dial("tcp", fmt.Sprintf("%s:%d", t.Host, port), conf)
	if err != nil {
		return nil, err
	}
	return &sshRunner{client: client}, nil
}

func (s *sshRunner) session(ctx context.Context) (*ssh.Session, error) {
	sess, err := s.client.NewSession()
	if err != nil {
		return nil, err
	}
	go func() {
		<-ctx.Done()
		_ = sess.Close()
	}()
	return sess, nil
}

func (s *sshRunner) RunStream(ctx context.Context, cmd string, onLine func(string)) error {
	sess, err := s.session(ctx)
	if err != nil {
		return err
	}
	defer sess.Close()
	stdout, err := sess.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := sess.StderrPipe()
	if err != nil {
		return err
	}
	if err := sess.Start(cmd); err != nil {
		return err
	}
	var wg sync.WaitGroup
	read := func(r io.Reader) {
		defer wg.Done()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			onLine(sc.Text())
		}
	}
	wg.Add(2)
	go read(stdout)
	go read(stderr)
	wg.Wait()
	return sess.Wait()
}

func (s *sshRunner) RunBytes(ctx context.Context, cmd string) ([]byte, error) {
	sess, err := s.session(ctx)
	if err != nil {
		return nil, err
	}
	defer sess.Close()
	out, err := sess.Output(cmd)
	if err != nil {
		return out, err
	}
	return out, nil
}

func (s *sshRunner) RunToFile(ctx context.Context, cmd, path string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sess, err := s.session(ctx)
	if err != nil {
		return err
	}
	defer sess.Close()
	sess.Stdout = f
	return sess.Run(cmd)
}

func (s *sshRunner) Close() error { return s.client.Close() }

func sudoPrefix(t Target) string {
	if t.UseSudo {
		return "sudo -n "
	}
	return ""
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func writeFile(ctx context.Context, r Runner, t Target, path string, content []byte, j *Job) error {
	if j != nil {
		j.log("$ write " + path)
	}
	b64 := base64Encode(content)
	dir := path
	if i := strings.LastIndex(path, "/"); i > 0 {
		dir = path[:i]
	}
	if dir != "" && dir != "/" {
		if err := r.RunStream(ctx, sudoPrefix(t)+"mkdir -p "+shellQuote(dir), noopLine); err != nil {
			return err
		}
	}
	if t.UseSudo {
		return r.RunStream(ctx, fmt.Sprintf("printf '%%s' %s | base64 -d | sudo -n tee %s > /dev/null",
			shellQuote(b64), shellQuote(path)), noopLine)
	}
	return r.RunStream(ctx, fmt.Sprintf("printf '%%s' %s | base64 -d > %s",
		shellQuote(b64), shellQuote(path)), noopLine)
}

func noopLine(string) {}
