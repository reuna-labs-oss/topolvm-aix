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
