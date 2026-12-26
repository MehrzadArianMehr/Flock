//go:build !windows

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// command starts a program in a group of its own, so that stopping it also
// stops the programs it started.
func command(ctx context.Context, program string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		// Listed before the kill, which would cut the family's ties.
		others := strays(cmd.Process.Pid, cmd.Dir)
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		for range 5 {
			if len(others) == 0 {
				break
			}
			for _, pid := range others {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
			time.Sleep(100 * time.Millisecond)
			others = strays(cmd.Process.Pid, cmd.Dir)
		}
		return err
	}
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

// strays finds what a renderer started outside its group. After Effects does
// that. They descend from the renderer, or were given its working folder,
// whose random name no other program knows.
func strays(root int, work string) []int {
	list, err := exec.Command("ps", "-Awwo", "pid=,ppid=,uid=,command=").Output()
	if err != nil {
		return nil
	}
	mark := ""
	if strings.HasPrefix(filepath.Base(work), workPrefix) {
		mark = work + string(filepath.Separator)
	}
	children, found, next := map[int][]int{}, map[int]bool{}, []int{root}
	for _, line := range strings.Split(string(list), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		pid, _ := strconv.Atoi(fields[0])
		parent, _ := strconv.Atoi(fields[1])
		if uid, err := strconv.Atoi(fields[2]); err != nil || uid != os.Getuid() || pid <= 1 {
			continue
		}
		children[parent] = append(children[parent], pid)
		if mark != "" && strings.Contains(line, mark) && !found[pid] {
			found[pid] = true
			next = append(next, pid)
		}
	}
	for ; len(next) > 0; next = next[1:] {
		for _, pid := range children[next[0]] {
			if !found[pid] {
				found[pid] = true
				next = append(next, pid)
			}
		}
	}
	delete(found, root)
	delete(found, os.Getpid())
	pids := make([]int, 0, len(found))
	for pid := range found {
		pids = append(pids, pid)
	}
	return pids
}
