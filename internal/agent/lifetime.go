package agent

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

// runManaged keeps the CLI (or Bash) and its children in a private process
// group. If the daemon dies, a context cancellation cannot run. A pipe whose
// only writer is in batond then closes, so the group leader terminates that
// group. The CLI keeps its original executable, environment and standard I/O.
// A parent-death signal on the CLI alone would leave its children running.
func runManaged(cmd *exec.Cmd) error {
	reader, writer, err := os.Pipe()
	if err != nil {
		return err
	}
	defer writer.Close()
	// No project input, startup files, credentials or inherited environment.
	// Setpgid with Pgid zero makes this child the leader of a new group before
	// exec. Signal target 0 is confined to that group, even if the parent died
	// between Start and Run.
	guard := exec.Command("/bin/sh", "-c", `IFS= read -r done || kill -KILL 0`)
	guard.Dir = "/"
	guard.Env = []string{}
	guard.Stdin = reader
	guard.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	err = guard.Start()
	reader.Close()
	if err != nil {
		return fmt.Errorf("start process group: %w", err)
	}
	cmd.SysProcAttr.Pgid = guard.Process.Pid
	err = cmd.Run()
	// Normal completion releases the guard. Cancellation may have already
	// terminated both processes. Always reap our child in either case.
	_, _ = writer.Write([]byte("done\n"))
	_ = guard.Wait()
	return err
}
