// Output of the AIX command mount, and the file /etc/filesystems.
//
// This file has no build tag, so that its tests run on every platform. Only
// the AIX build uses it.

package driver

import (
	"fmt"
	"slices"
	"strings"
)

// mountEntry represents one entry of the output of mount.
type mountEntry struct {
	device     string
	mountpoint string
}

// parseMountLines parses the output of mount with no arguments:
//
//	  node       mounted        mounted over    vfs       date        options
//	-------- ---------------  ---------------  ------ ------------ ---------------
//	         /dev/hd4         /                jfs2   Jan 01 00:02 rw,log=/dev/hd8
//
// A row that starts with a space has no node, and the options may be absent.
func parseMountLines(output string) []mountEntry {
	var entries []mountEntry
	headerDone := false
	for line := range strings.Lines(output) {
		if !headerDone {
			headerDone = strings.Contains(line, "-----")
			continue
		}
		fields := strings.Fields(line)
		if line[0] != ' ' && line[0] != '\t' && len(fields) > 0 {
			fields = fields[1:]
		}
		// The device, the mount point, the vfs and a date of three words.
		if len(fields) < 6 {
			continue
		}
		entries = append(entries, mountEntry{device: fields[0], mountpoint: fields[1]})
	}
	return entries
}

// mountSourceOf returns the device or directory that is mounted at mountpoint,
// or "" if there is none.
func mountSourceOf(mounts []mountEntry, mountpoint string) string {
	source := ""
	for _, m := range mounts {
		if m.mountpoint == mountpoint {
			source = m.device
		}
	}
	return source
}

// mountpointOf returns the first mount point of a device or directory, or "" if
// it is not mounted.
func mountpointOf(mounts []mountEntry, source string) string {
	for _, m := range mounts {
		if m.device == source {
			return m.mountpoint
		}
	}
	return ""
}

// buildMountOptions returns the options to mount the file system of a volume,
// which all its target paths share, and the ones to mount it at a target path.
func buildMountOptions(readOnly bool, flags []string) (volume, target []string) {
	volume, target = []string{"rw", "log=INLINE"}, []string{"rw"}
	if readOnly {
		target = []string{"ro"}
	}
	for _, flag := range flags {
		switch flag {
		case "rw":
		case "ro":
			target[0] = "ro"
		case "nosuid", "nodev":
			target = append(target, flag)
		default:
			volume = append(volume, flag)
		}
	}
	return volume, target
}

// addStanza returns the content of /etc/filesystems with a stanza for an
// existing JFS2 file system that is not mounted at boot. It replaces one for
// the same mount point.
func addStanza(content, mountpoint, device string) string {
	return removeStanza(content, mountpoint) + fmt.Sprintf(`
%s:
	dev		= %s
	vfs		= jfs2
	log		= INLINE
	mount		= false
	account		= false
`, mountpoint, device)
}

// removeStanza returns the content of /etc/filesystems without the stanza for
// mountpoint, which reaches up to the next stanza, comment or blank line, and
// without the blank line before it.
func removeStanza(content, mountpoint string) string {
	lines := strings.SplitAfter(content, "\n")
	start := slices.IndexFunc(lines, func(line string) bool {
		return strings.TrimRight(line, " \t\n") == mountpoint+":"
	})
	if start < 0 {
		return content
	}
	end := start + 1
	for end < len(lines) && strings.TrimSpace(lines[end]) != "" && strings.ContainsAny(lines[end][:1], " \t") {
		end++
	}
	if start > 0 && strings.TrimSpace(lines[start-1]) == "" {
		start--
	}
	return strings.Join(slices.Delete(lines, start, end), "")
}
