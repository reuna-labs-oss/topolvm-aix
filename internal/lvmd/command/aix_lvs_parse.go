// Names, labels, options and lslv output of AIX logical volumes.
//
// This file has no build tag, so that its tests run on every platform. Only
// the AIX build uses it.

package command

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// incompleteLabelPrefix marks the label of an LV that was not zeroed yet.
const incompleteLabelPrefix = "topolvm-new:"

// defaultStripeSize is the default of lvcreate. mklv needs a strip size: without
// one it ignores the stripe width and creates an LV that is not striped.
const defaultStripeSize = "64K"

// lslvInfo is the state of an LV as printed by `lslv <lv>`.
type lslvInfo struct {
	name          string // at most 15 characters
	vgName        string
	label         string // the TopoLVM volume name, empty if there is no label
	deviceSubtype string
	lps           uint64
	maxLPs        uint64
	ppSizeMiB     uint64
	stripeWidth   uint64 // 0 if the LV is not striped
	attr          string // synthesised 10-char LVM2-style lv_attr
}

// size returns the size in bytes.
func (i *lslvInfo) size() uint64 {
	return i.lps * i.ppSizeMiB << 20
}

// volumeName returns the name that the callers of lvmd use: the label if
// TopoLVM created the LV, otherwise the AIX name.
func (i *lslvInfo) volumeName() string {
	if i.label != "" && lvNameForUID(i.label) == i.name {
		return i.label
	}
	return i.name
}

// parseLslvOutput parses the output of `lslv <lv>`.
func parseLslvOutput(data []byte) (lslvInfo, error) {
	kv := parseKVOutput(data)
	info := lslvInfo{
		name:          kv["LOGICAL VOLUME"],
		vgName:        kv["VOLUME GROUP"],
		label:         kv["LABEL"],
		deviceSubtype: kv["DEVICESUBTYPE"],
	}
	if info.name == "" || info.vgName == "" {
		return lslvInfo{}, errors.New("lslv: no LOGICAL VOLUME or VOLUME GROUP")
	}
	if info.label == "None" {
		info.label = ""
	}

	for key, p := range map[string]*uint64{
		"LPs":     &info.lps,
		"MAX LPs": &info.maxLPs,
		"PP SIZE": &info.ppSizeMiB,
	} {
		n, err := parseCount(kv, key)
		if err != nil {
			return lslvInfo{}, fmt.Errorf("lslv: %w", err)
		}
		*p = n
	}
	if _, ok := kv["STRIPE WIDTH"]; ok {
		n, err := parseCount(kv, "STRIPE WIDTH")
		if err != nil {
			return lslvInfo{}, fmt.Errorf("lslv: %w", err)
		}
		info.stripeWidth = n
	}
	copies, err := parseCount(kv, "COPIES")
	if err != nil {
		return lslvInfo{}, fmt.Errorf("lslv: %w", err)
	}
	info.attr = lvAttrForAIX(kv["PERMISSION"], copies, kv["LV STATE"], kv["VG STATE"])
	return info, nil
}

// uidToAIXName derives a deterministic AIX LV name, which has at most 15
// characters, from a TopoLVM volume UID.
func uidToAIXName(uid string) string {
	return fmt.Sprintf("tv%08x", fnv32a([]byte(uid)))
}

// fnv32a computes the FNV-1a 32-bit hash.
func fnv32a(data []byte) uint32 {
	const (
		offset32 uint32 = 2166136261
		prime32  uint32 = 16777619
	)
	h := offset32
	for _, b := range data {
		h ^= uint32(b)
		h *= prime32
	}
	return h
}

// uuidRE matches a standard 36-char RFC 4122 UUID (lower-case).
var uuidRE = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// lvNameForUID returns the AIX name for a TopoLVM UID, or the value itself
// if it is not a UUID.
func lvNameForUID(uid string) string {
	if uuidRE.MatchString(strings.ToLower(uid)) {
		return uidToAIXName(uid)
	}
	return uid
}

// lvAttrForAIX synthesises a 10-char LVM2-style lv_attr string from lslv data.
func lvAttrForAIX(permission string, copies uint64, lvState, vgState string) string {
	volType := byte('-')
	if copies > 1 {
		volType = 'm'
	}

	perm := byte('w')
	if strings.Contains(permission, "read/only") || strings.Contains(permission, "read only") {
		perm = 'r'
	}

	open := byte('-')
	lsLower := strings.ToLower(lvState)
	if strings.HasPrefix(lsLower, "open") {
		open = 'o'
	}

	health := byte('-')
	if strings.Contains(lsLower, "stale") {
		health = 'p'
	}
	if strings.Contains(strings.ToLower(vgState), "partial") {
		health = 'p'
	}

	return fmt.Sprintf("%c%c%c%c%c%c%c%c%c%c",
		volType, perm, 'n', '-', 'a', open, '-', '-', health, '-')
}

// mklvFlags builds mklv arguments from the settings of a device-class. mklv
// calls the number of stripes the stripe width (-C).
func mklvFlags(stripe uint, stripeSize string, lvcreateOptions []string) []string {
	var flags []string
	if stripe > 1 {
		if stripeSize == "" {
			stripeSize = defaultStripeSize
		}
		flags = append(flags, "-C", strconv.FormatUint(uint64(stripe), 10), "-S", normaliseStripeSize(stripeSize))
	}
	return append(flags, lvcreateOptions...)
}

// mklvStripeWidth returns the value of -C in flags, or 1.
func mklvStripeWidth(flags []string) uint64 {
	width := uint64(1)
	for i, flag := range flags {
		value, ok := strings.CutPrefix(flag, "-C")
		if !ok {
			continue
		}
		if value == "" && i+1 < len(flags) {
			value = flags[i+1]
		}
		if n, err := strconv.ParseUint(value, 10, 64); err == nil && n > 0 {
			width = n
		}
	}
	return width
}

// normaliseStripeSize converts a strip size of lvcreate to one of mklv: it
// needs an upper-case unit, and lvcreate's default unit is KiB.
func normaliseStripeSize(s string) string {
	if s != "" && unicode.IsDigit(rune(s[len(s)-1])) {
		return s + "K"
	}
	return strings.ToUpper(s)
}

// bytesToLPs converts a byte count to a number of logical partitions, rounded
// up to a multiple of the stripe width.
func bytesToLPs(sizeBytes, ppSizeMiB, stripeWidth uint64) uint64 {
	ppBytes := ppSizeMiB << 20
	lps := (sizeBytes + ppBytes - 1) / ppBytes
	if stripeWidth > 1 {
		lps = (lps + stripeWidth - 1) / stripeWidth * stripeWidth
	}
	return lps
}

// mklvPhysicalVolumes converts the physical-volumes of an lvcreate-option-class
// to the PV names that mklv takes: "hdisk3", not "/dev/hdisk3". AIX has no PV
// tags.
func mklvPhysicalVolumes(physicalVolumes []string) ([]string, error) {
	var names []string
	for _, pv := range physicalVolumes {
		name := strings.TrimPrefix(pv, "/dev/")
		if name == "" || strings.ContainsAny(name, "@/") {
			return nil, fmt.Errorf("invalid physical volume %q: AIX takes a name such as hdisk3 or /dev/hdisk3, and has no PV tags", pv)
		}
		names = append(names, name)
	}
	return names, nil
}
