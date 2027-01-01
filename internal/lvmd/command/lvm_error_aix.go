//go:build aix

package command

import (
	"bytes"
	"errors"
	"fmt"
)

// aixNotFoundCode is the code of the messages "Unable to find ... in the
// Device Configuration Database" of lsvg, lslv and others.
const aixNotFoundCode = "0516-306"

// aixCmdErr wraps an error from an AIX LVM command.
type aixCmdErr struct {
	cmd    string
	args   []string
	err    error
	stderr []byte
}

func (e *aixCmdErr) Error() string {
	return fmt.Sprintf("%s %v: %v: %s", e.cmd, e.args, e.err, bytes.TrimSpace(e.stderr))
}

func (e *aixCmdErr) Unwrap() error { return e.err }

// IsLVMNotFound returns true when the AIX command reported that the
// requested VG or LV does not exist.
func IsLVMNotFound(err error) bool {
	var ce *aixCmdErr
	return errors.As(err, &ce) && bytes.Contains(ce.stderr, []byte(aixNotFoundCode))
}
