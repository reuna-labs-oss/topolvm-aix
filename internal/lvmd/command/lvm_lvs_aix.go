//go:build aix

package command

import (
	"context"
	"errors"
	"fmt"

	"golang.org/x/sys/unix"
)

// deviceSubtypeNoLVCB is the DEVICESUBTYPE in lslv of an LV whose control block
// (LVCB) is only in the VGDA, so that the data of the LV starts at offset 0.
// lslv prints no DEVICESUBTYPE for an LV that has the LVCB in its first block.
const deviceSubtypeNoLVCB = "DS_LVZ"

// lv holds the state of one AIX logical volume.
type lv struct {
	lslvInfo
	major uint32
	minor uint32
}

func (l *lv) path() string { return "/dev/" + l.name }

// fetchAllLVsForVG runs `lsvg -l <vg>` and lslv for every LV. There is no
// command that prints the labels of all LVs.
func fetchAllLVsForVG(ctx context.Context, vgName string) ([]lv, error) {
	out, err := runLsvg(ctx, "-l", vgName)
	if err != nil {
		return nil, err
	}
	names, err := parseLsvgL(out)
	if err != nil {
		return nil, err
	}

	lvs := make([]lv, 0, len(names))
	for _, name := range names {
		l, err := fetchOneLV(ctx, vgName, name)
		if errors.Is(err, ErrNotFound) {
			// It was removed after lsvg.
			continue
		}
		if err != nil {
			return nil, err
		}
		lvs = append(lvs, l)
	}
	return lvs, nil
}

// fetchOneLV runs `lslv <lv>`. lvName is the AIX name: lslv does not take labels.
func fetchOneLV(ctx context.Context, vgName, lvName string) (lv, error) {
	out, err := runAIXCommand(ctx, cmdLslv, lvName)
	if err != nil {
		if IsLVMNotFound(err) {
			return lv{}, errors.Join(ErrNotFound, err)
		}
		return lv{}, err
	}
	info, err := parseLslvOutput(out)
	if err != nil {
		return lv{}, fmt.Errorf("logical volume %q: %w", lvName, err)
	}
	if info.vgName != vgName {
		return lv{}, fmt.Errorf("%w: logical volume %q is in volume group %q, not %q", ErrNotFound, lvName, info.vgName, vgName)
	}

	l := lv{lslvInfo: info}
	var st unix.Stat_t
	if err := unix.Stat(l.path(), &st); err != nil {
		return lv{}, fmt.Errorf("stat %s: %w", l.path(), err)
	}
	l.major, l.minor = unix.Major(st.Rdev), unix.Minor(st.Rdev)
	return l, nil
}
