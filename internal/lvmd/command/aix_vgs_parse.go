// Output of the AIX command lsvg.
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
)

// lsvgInfo is the state of a VG as printed by `lsvg <vg>`.
type lsvgInfo struct {
	name      string
	ppSizeMiB uint64
	totalPPs  uint64
	freePPs   uint64
}

// parseLsvgOutput parses the output of `lsvg <vg>`.
func parseLsvgOutput(data []byte) (lsvgInfo, error) {
	kv := parseKVOutput(data)
	info := lsvgInfo{name: kv["VOLUME GROUP"]}
	if info.name == "" {
		return lsvgInfo{}, errors.New("lsvg: no VOLUME GROUP")
	}
	for key, p := range map[string]*uint64{
		"PP SIZE":   &info.ppSizeMiB,
		"TOTAL PPs": &info.totalPPs,
		"FREE PPs":  &info.freePPs,
	} {
		n, err := parseCount(kv, key)
		if err != nil {
			return lsvgInfo{}, fmt.Errorf("lsvg: %w", err)
		}
		*p = n
	}
	return info, nil
}

// checkLsvgType returns an error unless the output of `lsvg <vg>` is that of a
// scalable or big VG. In an original VG every LV has its control block (LVCB),
// which also holds the label, in its first block, where the user of the LV
// overwrites it.
//
// lsvg does not print the type, but the limits tell it: only a scalable VG can
// have 1024 PVs, and the others have a fixed number of PPs per VG, which the
// factor of `mkvg -t` does not change.
func checkLsvgType(data []byte) error {
	kv := parseKVOutput(data)
	maxPVs, err := parseCount(kv, "MAX PVs")
	if err != nil {
		return fmt.Errorf("cannot determine the type of the volume group: %w", err)
	}
	if maxPVs == 1024 {
		return nil
	}
	maxPPs, err := parseCount(kv, "MAX PPs per VG")
	if err != nil {
		return fmt.Errorf("cannot determine the type of the volume group: %w", err)
	}
	switch maxPPs {
	case 130048:
		return nil
	case 32512:
		return errors.New("this is an original volume group; TopoLVM needs a scalable (mkvg -S) or big (mkvg -B) one")
	}
	return fmt.Errorf("cannot determine the type of the volume group: MAX PVs is %d and MAX PPs per VG is %d", maxPVs, maxPPs)
}

// kvKeyRE matches a key in the two-column output of lsvg and lslv.
//
// A key is one or more words separated by single spaces and followed by a
// colon. It is at the start of the line or after two or more spaces. The keys
// LABEL and PERMISSION follow a value of any length (mount point and LV
// identifier), and then there is only one space before them.
var kvKeyRE = regexp.MustCompile(`(?:^|\s{2,})([A-Z][A-Za-z0-9]*(?: (?:per|[A-Z][A-Za-z0-9]*))*)\s*:|\s(LABEL|PERMISSION):`)

// parseKVOutput parses the two-column output of lsvg and lslv.
func parseKVOutput(data []byte) map[string]string {
	kv := make(map[string]string)
	for line := range strings.Lines(string(data)) {
		locs := kvKeyRE.FindAllStringSubmatchIndex(line, -1)
		for i, loc := range locs {
			start, end := loc[2], loc[3]
			if start < 0 {
				start, end = loc[4], loc[5]
			}
			valueEnd := len(line)
			if i+1 < len(locs) {
				valueEnd = locs[i+1][0]
			}
			kv[line[start:end]] = strings.TrimSpace(line[loc[1]:valueEnd])
		}
	}
	return kv
}

// parseCount parses the number at the start of a value, such as "64
// megabyte(s)" or "318 (20352 megabytes)".
func parseCount(kv map[string]string, key string) (uint64, error) {
	raw, ok := kv[key]
	if !ok {
		return 0, fmt.Errorf("%s not found", key)
	}
	first, _, _ := strings.Cut(raw, " ")
	n, err := strconv.ParseUint(first, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("cannot parse %s %q: %w", key, raw, err)
	}
	return n, nil
}

// parseLsvgL parses the output of `lsvg -l <vg>` and returns LV names.
//
//	datavg:
//	LV NAME      TYPE    LPs   PPs   PVs  LV STATE    MOUNT POINT
//	fslv00       jfs2    192   192   1    open/syncd  /data
func parseLsvgL(data []byte) ([]string, error) {
	var names []string
	headerFound := false
	for line := range strings.Lines(string(data)) {
		if strings.HasPrefix(line, "LV NAME") {
			headerFound = true
			continue
		}
		if fields := strings.Fields(line); headerFound && len(fields) > 0 {
			names = append(names, fields[0])
		}
	}
	if !headerFound {
		return nil, errors.New("lsvg -l: no LV NAME header")
	}
	return names, nil
}
