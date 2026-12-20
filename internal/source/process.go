// Package source supervises explicitly configured local programs.
package source

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"

	"pipej/internal/pathtrust"
)

const stopGrace = 3 * time.Second

func localFile(path string, executable bool) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("source program or script must be an absolute path")
	}
	resolved, info, err := pathtrust.Resolve(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", errors.New("source program or script was not found")
	}
	if err != nil || !info.Mode().IsRegular() ||
		(executable && (info.Mode().Perm()&0111 == 0 || info.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0)) {
		return "", errors.New("source program or script is not trusted; check its owner and path permissions")
	}
	if executable && slices.Contains([]string{"sh", "bash", "zsh", "dash", "fish", "ksh", "csh", "tcsh", "sudo", "doas", "su", "env"}, filepath.Base(resolved)) {
		return "", errors.New("source executable must be the configured program, without shell or privilege wrappers")
	}
	return resolved, nil
}

type child struct {
	cmd  *exec.Cmd
	out  *os.File
	done chan struct{}
	mu   sync.Mutex
	err  error
	dead bool
}

func startChild(path string, args []string, output bool) (*child, error) {
	if os.Geteuid() == 0 {
		return nil, errors.New("managed sources must run as an unprivileged user")
	}
	path, err := localFile(path, true)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(path, args...)
	cmd.Dir = filepath.Dir(path)
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "PYTHONNOUSERSITE=1", "PYTHONDONTWRITEBYTECODE=1"}
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Env = append(cmd.Env, "HOME="+home)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	p := &child{cmd: cmd, done: make(chan struct{})}
	var writer *os.File
	if output {
		p.out, writer, err = os.Pipe()
		if err != nil {
			return nil, errors.New("cannot create source output pipe")
		}
		defer writer.Close()
		cmd.Stdout = writer
	}
	if err := cmd.Start(); err != nil {
		if p.out != nil {
			p.out.Close()
		}
		return nil, errors.New("cannot start the configured source executable")
	}
	go p.reap()
	return p, nil
}

func (p *child) reap() {
	err := waitForExit(p.cmd.Process.Pid)
	p.mu.Lock()
	// The unreaped leader still reserves this process-group identity.
	_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
	p.err = p.cmd.Wait()
	if err != nil {
		p.err = errors.New("cannot observe source process exit")
	}
	p.dead = true
	p.mu.Unlock()
	close(p.done)
}

func (p *child) signal(sig syscall.Signal) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.dead {
		_ = syscall.Kill(-p.cmd.Process.Pid, sig)
	}
}

func (p *child) stop() {
	p.stopWithin(stopGrace)
}

func (p *child) stopWithin(grace time.Duration) {
	p.signal(syscall.SIGTERM)
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-p.done:
	case <-timer.C:
		p.signal(syscall.SIGKILL)
		<-p.done
	}
	if p.out != nil {
		p.out.Close()
	}
}
