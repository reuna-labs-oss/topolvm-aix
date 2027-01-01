//go:build aix

package command

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// getVGReport fetches a single VG's info using `lsvg <name>`.
func getVGReport(ctx context.Context, name string) (lsvgInfo, error) {
	out, err := runLsvg(ctx, name)
	if err != nil {
		return lsvgInfo{}, err
	}
	info, err := parseLsvgOutput(out)
	if err != nil {
		return lsvgInfo{}, fmt.Errorf("volume group %q: %w", name, err)
	}
	if info.name != name {
		return lsvgInfo{}, fmt.Errorf("lsvg %s printed volume group %q", name, info.name)
	}
	return info, nil
}

// CheckVolumeGroupType returns an error if the named VG is an original VG, or
// if its type cannot be determined.
func CheckVolumeGroupType(ctx context.Context, name string) error {
	out, err := runLsvg(ctx, name)
	if err != nil {
		return err
	}
	return checkLsvgType(out)
}

// runLsvg runs lsvg with args and joins ErrNotFound to the error if the VG does
// not exist.
func runLsvg(ctx context.Context, args ...string) ([]byte, error) {
	out, err := runAIXCommand(ctx, cmdLsvg, args...)
	if IsLVMNotFound(err) {
		return nil, errors.Join(ErrNotFound, err)
	}
	return out, err
}

// listOnlineVGNames returns the names of all online VGs via `lsvg -o`.
func listOnlineVGNames(ctx context.Context) ([]string, error) {
	out, err := runLsvg(ctx, "-o")
	if err != nil {
		return nil, err
	}
	return strings.Fields(string(out)), nil
}
