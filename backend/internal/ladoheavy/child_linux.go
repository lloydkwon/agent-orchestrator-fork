//go:build linux

package ladoheavy

import (
	"os"
	"os/exec"
	"runtime"
	"syscall"
)

// childProcess starts cmd so the kernel kills it when this process dies,
// sends it on started, and waits for it.
//
// Pdeathsig fires when the thread that started the child ends, not only the
// process, and Go ends idle threads at will. So this goroutine locks its
// thread before the start and keeps it until the child is gone.
func childProcess(cmd *exec.Cmd, started chan<- *os.Process) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if err := cmd.Start(); err != nil {
		return err
	}
	started <- cmd.Process
	return cmd.Wait()
}
