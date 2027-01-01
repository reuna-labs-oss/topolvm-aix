//go:build aix

// The VolumeGroup and LogicalVolume API on AIX.
//
// Differences from LVM2:
//
//   - LV names have at most 15 characters, so the volume name of TopoLVM (a
//     UID) is in the LV label and the LV name is derived from it.
//   - There are no thin pools, no snapshots and no tags.
//   - Sizes are rounded up to whole physical partitions.

package command

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"

	"github.com/topolvm/topolvm"
)

const (
	cmdLsvg     = "/usr/sbin/lsvg"
	cmdLslv     = "/usr/sbin/lslv"
	cmdMklv     = "/usr/sbin/mklv"
	cmdExtendlv = "/usr/sbin/extendlv"
	cmdRmlv     = "/usr/sbin/rmlv"
	cmdChlv     = "/usr/sbin/chlv"
)

// maxLVNameLen is the limit of AIX for the length of an LV name.
const maxLVNameLen = 15

// ErrNotFound is returned when a VG or LV is not found.
var ErrNotFound = errors.New("not found")

// ErrNoMultipleOfSectorSize is returned when a volume is requested that is
// smaller than the minimum sector size.
var ErrNoMultipleOfSectorSize = fmt.Errorf("cannot create volume as given size "+
	"is not a multiple of %d and could get rejected", topolvm.MinimumSectorSize)

var errNoThinPools = errors.New("thin pools are not supported on AIX")

// VolumeGroup represents an AIX volume group.
type VolumeGroup struct {
	state lsvgInfo
}

// Update refreshes the VolumeGroup state from the OS.
func (vg *VolumeGroup) Update(ctx context.Context) error {
	newVG, err := FindVolumeGroup(ctx, vg.Name())
	if err != nil {
		return err
	}
	vg.state = newVG.state
	return nil
}

// Name returns the volume group name.
func (vg *VolumeGroup) Name() string { return vg.state.name }

// Size returns the capacity of the volume group in bytes.
func (vg *VolumeGroup) Size() (uint64, error) {
	return vg.state.totalPPs * vg.state.ppSizeMiB << 20, nil
}

// Free returns the free space of the volume group in bytes.
func (vg *VolumeGroup) Free() (uint64, error) {
	return vg.state.freePPs * vg.state.ppSizeMiB << 20, nil
}

// FindVolumeGroup finds a named volume group.
func FindVolumeGroup(ctx context.Context, name string) (*VolumeGroup, error) {
	state, err := getVGReport(ctx, name)
	if err != nil {
		return nil, err
	}
	return &VolumeGroup{state: state}, nil
}

// SearchVolumeGroupList finds a VG by name in a pre-fetched slice.
func SearchVolumeGroupList(vgs []*VolumeGroup, name string) (*VolumeGroup, error) {
	for _, vg := range vgs {
		if vg.Name() == name {
			return vg, nil
		}
	}
	return nil, ErrNotFound
}

// ListVolumeGroups lists all online VGs.
func ListVolumeGroups(ctx context.Context) ([]*VolumeGroup, error) {
	names, err := listOnlineVGNames(ctx)
	if err != nil {
		return nil, err
	}
	groups := make([]*VolumeGroup, 0, len(names))
	for _, name := range names {
		vg, err := FindVolumeGroup(ctx, name)
		if errors.Is(err, ErrNotFound) {
			// It was exported after `lsvg -o`.
			continue
		}
		if err != nil {
			return nil, err
		}
		groups = append(groups, vg)
	}
	return groups, nil
}

// FindVolume finds a logical volume by its TopoLVM volume name.
func (vg *VolumeGroup) FindVolume(ctx context.Context, name string) (*LogicalVolume, error) {
	l, err := fetchOneLV(ctx, vg.Name(), lvNameForUID(name))
	if err != nil {
		return nil, err
	}
	if l.volumeName() != name {
		return nil, fmt.Errorf("%w: logical volume %s has the label %q, not %q", ErrNotFound, l.name, l.label, name)
	}
	return &LogicalVolume{vg: vg, state: l}, nil
}

// ListVolumes lists all logical volumes in this volume group.
func (vg *VolumeGroup) ListVolumes(ctx context.Context) (map[string]*LogicalVolume, error) {
	lvs, err := fetchAllLVsForVG(ctx, vg.Name())
	if err != nil {
		return nil, err
	}
	ret := make(map[string]*LogicalVolume, len(lvs))
	for _, l := range lvs {
		ret[l.volumeName()] = &LogicalVolume{vg: vg, state: l}
	}
	return ret, nil
}

// CreateVolume creates a logical volume.
// name is the TopoLVM volume name, from which the name of the LV is derived.
// physicalVolumes restricts allocation to the given PVs.
//
// The LV gets its final label only when its head is zeroed. Until then it is
// not listed under name, so that a volume with the data of a former one is not
// used even if lvmd stops halfway.
func (vg *VolumeGroup) CreateVolume(ctx context.Context, name string, size uint64, _ []string, stripe uint, stripeSize string,
	lvcreateOptions []string, physicalVolumes []string) error {
	if size%uint64(topolvm.MinimumSectorSize) != 0 {
		return ErrNoMultipleOfSectorSize
	}
	pvs, err := mklvPhysicalVolumes(physicalVolumes)
	if err != nil {
		return err
	}

	aixName := lvNameForUID(name)
	if len(aixName) > maxLVNameLen {
		// mklv would truncate it and succeed.
		return fmt.Errorf("volume name %q is neither a UID nor a name of at most %d characters", name, maxLVNameLen)
	}
	if l, err := fetchOneLV(ctx, vg.Name(), aixName); err == nil && l.label == incompleteLabelPrefix+name {
		if _, err := runAIXCommand(ctx, cmdRmlv, "-f", aixName); err != nil {
			return err
		}
	} else if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}

	flags := mklvFlags(stripe, stripeSize, lvcreateOptions)
	lps := max(1, bytesToLPs(size, vg.state.ppSizeMiB, mklvStripeWidth(flags)))
	// -T O keeps the control block out of the data of an LV in a big VG. In a
	// scalable VG it always is.
	args := slices.Concat(
		[]string{"-T", "O", "-y", aixName, "-L", incompleteLabelPrefix + name},
		flags,
		[]string{vg.Name(), strconv.FormatUint(lps, 10)},
		pvs,
	)
	if _, err := runAIXCommand(ctx, cmdMklv, args...); err != nil {
		return err
	}

	// From here on the LV has to be completed or removed.
	ctx = context.WithoutCancel(ctx)
	if err := vg.completeVolume(ctx, aixName, name); err != nil {
		if _, rmErr := runAIXCommand(ctx, cmdRmlv, "-f", aixName); rmErr != nil {
			err = errors.Join(err, rmErr)
		}
		return err
	}
	return nil
}

// completeVolume zeroes the head of a new LV and gives the LV its label.
func (vg *VolumeGroup) completeVolume(ctx context.Context, aixName, name string) error {
	l, err := fetchOneLV(ctx, vg.Name(), aixName)
	if err != nil {
		return err
	}
	if l.deviceSubtype != deviceSubtypeNoLVCB {
		return fmt.Errorf("logical volume %s has its control block in the first block of its data; "+
			"TopoLVM needs a scalable (mkvg -S) or big (mkvg -B) volume group", aixName)
	}
	if err := zeroLVHead("/dev/r"+aixName, 1<<20); err != nil {
		return fmt.Errorf("cannot zero the head of %s: %w", aixName, err)
	}
	_, err = runAIXCommand(ctx, cmdChlv, "-L", name, aixName)
	return err
}

// zeroLVHead zeroes the first size bytes of the raw device at path, where the
// signature of a former file system would be.
func zeroLVHead(path string, size int) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = f.Write(make([]byte, size))
	return errors.Join(err, f.Close())
}

// RemoveVolume removes the named LV from the VG.
func (vg *VolumeGroup) RemoveVolume(ctx context.Context, name string) error {
	l, err := fetchOneLV(ctx, vg.Name(), lvNameForUID(name))
	if err != nil {
		return err
	}
	if l.volumeName() != name && l.label != incompleteLabelPrefix+name {
		return fmt.Errorf("%w: logical volume %s has the label %q, not %q", ErrNotFound, l.name, l.label, name)
	}
	_, err = runAIXCommand(ctx, cmdRmlv, "-f", l.name)
	return err
}

// FindPool is not supported on AIX.
func (vg *VolumeGroup) FindPool(_ context.Context, _ string) (*ThinPool, error) {
	return nil, errNoThinPools
}

// ListPools always returns empty on AIX.
func (vg *VolumeGroup) ListPools(_ context.Context, _ string) (map[string]*ThinPool, error) {
	return nil, nil
}

// CreatePool is not supported on AIX.
func (vg *VolumeGroup) CreatePool(_ context.Context, _ string, _ uint64) (*ThinPool, error) {
	return nil, errNoThinPools
}

// ThinPool exists only because the code shared with Linux refers to it. There
// is no way to get one on AIX.
type ThinPool struct{}

// ThinPoolUsage holds current usage data for a thin pool.
type ThinPoolUsage struct {
	DataPercent     float64
	MetadataPercent float64
	VirtualBytes    uint64
	SizeBytes       uint64
}

// FreeBytes returns an error on AIX.
func (t ThinPoolUsage) FreeBytes(_ float64) (uint64, error) { return 0, errNoThinPools }

// Name returns an empty name on AIX.
func (t *ThinPool) Name() string { return "" }

// Resize returns an error on AIX.
func (t *ThinPool) Resize(_ context.Context, _ uint64) error { return errNoThinPools }

// ListVolumes returns an error on AIX.
func (t *ThinPool) ListVolumes(_ context.Context) (map[string]*LogicalVolume, error) {
	return nil, errNoThinPools
}

// FindVolume returns an error on AIX.
func (t *ThinPool) FindVolume(_ context.Context, _ string) (*LogicalVolume, error) {
	return nil, errNoThinPools
}

// CreateVolume returns an error on AIX.
func (t *ThinPool) CreateVolume(_ context.Context, _ string, _ uint64, _ []string, _ uint, _ string, _ []string, _ []string) error {
	return errNoThinPools
}

// Usage returns an error on AIX.
func (t *ThinPool) Usage(_ context.Context) (*ThinPoolUsage, error) { return nil, errNoThinPools }

// LogicalVolume represents a logical volume.
type LogicalVolume struct {
	vg    *VolumeGroup
	state lv
}

// Name returns the TopoLVM volume name, or the LV name if TopoLVM did not
// create the LV.
func (l *LogicalVolume) Name() string { return l.state.volumeName() }

// Path returns the path to the block device of the logical volume.
func (l *LogicalVolume) Path() string { return l.state.path() }

// Size returns the size of the volume.
func (l *LogicalVolume) Size() uint64 { return l.state.size() }

// IsThin always returns false on AIX.
func (l *LogicalVolume) IsThin() bool { return false }

// MajorNumber returns the device major number.
func (l *LogicalVolume) MajorNumber() uint32 { return l.state.major }

// MinorNumber returns the device minor number.
func (l *LogicalVolume) MinorNumber() uint32 { return l.state.minor }

// Tags always returns nil on AIX.
func (l *LogicalVolume) Tags() []string { return nil }

// Attr returns the synthesised lv_attr string.
func (l *LogicalVolume) Attr() string { return l.state.attr }

// ThinSnapshot is not supported on AIX.
func (l *LogicalVolume) ThinSnapshot(_ context.Context, _ string, _ []string) error {
	return errNoThinPools
}

// Activate is used only for snapshots, which are not supported on AIX.
func (l *LogicalVolume) Activate(_ context.Context, _ string) error { return errNoThinPools }

// Resize grows the logical volume.  Shrinking is not supported.
func (l *LogicalVolume) Resize(ctx context.Context, newSize uint64) error {
	if l.Size() > newSize {
		return fmt.Errorf("volume cannot be shrunk")
	}
	name := l.state.name
	lps := bytesToLPs(newSize, l.state.ppSizeMiB, l.state.stripeWidth)
	if lps == l.state.lps {
		return nil
	}

	// mklv limits an LV to 512 LPs, or to its initial size if that is larger.
	if lps > l.state.maxLPs {
		if _, err := runAIXCommand(ctx, cmdChlv, "-x", strconv.FormatUint(lps, 10), name); err != nil {
			return err
		}
	}
	if _, err := runAIXCommand(ctx, cmdExtendlv, name, strconv.FormatUint(lps-l.state.lps, 10)); err != nil {
		return err
	}

	state, err := fetchOneLV(ctx, l.vg.Name(), name)
	if err != nil {
		return err
	}
	l.state = state
	if l.Size() < newSize {
		return fmt.Errorf("logical volume %s has %d bytes after extendlv, expected %d", name, l.Size(), newSize)
	}
	return nil
}
