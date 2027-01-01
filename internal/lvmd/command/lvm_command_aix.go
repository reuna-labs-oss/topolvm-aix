//go:build aix

package command

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/log"
)

// SetLVMPath does nothing on AIX, where every operation has a command of its own.
func SetLVMPath(_ string) {}

// SetLVMCommandPrefix does nothing on AIX.
func SetLVMCommandPrefix(_ []string) {}

const (
	verbosityLVMStateUpdate   = 1
	verbosityLVMStateNoUpdate = 4
)

// aixReadCommands are the commands that only read LVM state. As on Linux, they
// are stopped when their context ends, and the others, which change LVM state,
// are not: killing mklv or extendlv halfway can leave the ODM and the VGDA
// inconsistent.
var aixReadCommands = map[string]bool{
	cmdLsvg: true,
	cmdLslv: true,
}

// aixReadCommandWaitDelay bounds how long to wait for the output of a read
// command to close after its context ended.
const aixReadCommandWaitDelay = 10 * time.Second

// runAIXCommand runs the given AIX command and returns its stdout.
// stderr is captured and included in errors.
func runAIXCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	logger := log.FromContext(ctx)
	read := aixReadCommands[name]
	verbosity := verbosityLVMStateUpdate
	if read {
		verbosity = verbosityLVMStateNoUpdate
	}
	logger.V(verbosity).Info("invoking AIX command", "cmd", name, "args", args)

	var cmd *exec.Cmd
	if read {
		cmd = exec.CommandContext(ctx, name, args...)
		cmd.WaitDelay = aixReadCommandWaitDelay
	} else {
		if err := ctx.Err(); err != nil {
			return nil, &aixCmdErr{cmd: name, args: args, err: err}
		}
		cmd = exec.Command(name, args...)
	}
	// The output is parsed, and depends on the locale.
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Start()
	if err == nil {
		if !read {
			done := make(chan struct{})
			defer close(done)
			go warnWhileRunning(logger, cmd, lvmCommandWarningThreshold, done)
		}
		err = cmd.Wait()
	}
	if err != nil {
		return nil, &aixCmdErr{cmd: name, args: args, err: err, stderr: stderr.Bytes()}
	}
	return stdout.Bytes(), nil
}
