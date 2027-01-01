package filesystem

import "errors"

const (
	jfs2SuperblockOffset = 0x8000
	jfs2Magic            = "J2FS"

	// deviceHeadSize is how much of a device DetectFilesystem reads on AIX.
	// lvmd zeroes as much of a new volume.
	deviceHeadSize = 1 << 20
)

// detectJFS2 returns "jfs2" if head, the start of a device, has a JFS2
// superblock, and "" if it is blank. AIX has no blkid to tell what else there
// could be, so other data is an error and the device does not get formatted.
func detectJFS2(head []byte) (string, error) {
	if len(head) >= jfs2SuperblockOffset+len(jfs2Magic) &&
		string(head[jfs2SuperblockOffset:jfs2SuperblockOffset+len(jfs2Magic)]) == jfs2Magic {
		return "jfs2", nil
	}
	for _, b := range head {
		if b != 0 {
			return "", errors.New("the device has data that is not a JFS2 file system")
		}
	}
	return "", nil
}
