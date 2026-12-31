//go:build aix

// lvm_command_aix.go – AIX shims for the LVM command infrastructure.
//
// On AIX there is no single `lvm` binary; each operation uses a dedicated
// command (mklv, extendlv, rmlv, chlv, lsvg, lslv, …).  The Linux functions
// callLVM/callLVMInto/callLVMStreamed are therefore not used.  They are
// provided as stubs so that any compile-time reference in shared code does not
// break the AIX build.
//
// SetLVMPath and SetLVMCommandPrefix are documented as no-ops on AIX per
// note 3.6 of the design document.

package command

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/log"
)

// On AIX, lvmCommandPrefix is not used (there is no single lvm binary).
// The variable is kept so that SetLVMPath/SetLVMCommandPrefix compile.
var lvmCommandPrefix = []string{"/sbin/lvm"}

// SetLVMPath is a no-op on AIX.
func SetLVMPath(_ string) {}

// SetLVMCommandPrefix is a no-op on AIX.
func SetLVMCommandPrefix(_ []string) {}

// aixReadCommands are the commands that only read LVM state. As on Linux, they
// are stopped when their context ends, and the others, which change LVM state,
// are not: killing mklv or extendlv halfway can leave the ODM and the VGDA
// inconsistent.
var aixReadCommands = map[string]bool{
	"/usr/sbin/lsvg": true,
	"/usr/sbin/lslv": true,
}

// aixReadCommandWaitDelay bounds how long to wait for the output of a read
// command to close after its context ended.
const aixReadCommandWaitDelay = 10 * time.Second

// runAIXCommand runs the given AIX command and returns its stdout.
// stderr is captured and included in errors.
func runAIXCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	logger := log.FromContext(ctx)
	logger.V(verbosityLVMStateNoUpdate).Info("invoking AIX command", "cmd", name, "args", args)

	var cmd *exec.Cmd
	read := aixReadCommands[name]
	if read {
		cmd = exec.CommandContext(ctx, name, args...)
		cmd.WaitDelay = aixReadCommandWaitDelay
	} else {
		if err := ctx.Err(); err != nil {
			return nil, &aixCmdErr{cmd: name, args: args, err: err}
		}
		cmd = exec.Command(name, args...)
	}
	cmd.Env = os.Environ()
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
