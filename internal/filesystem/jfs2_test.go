package filesystem

import "testing"

func TestDetectJFS2(t *testing.T) {
	head := make([]byte, deviceHeadSize)
	if fs, err := detectJFS2(head); err != nil || fs != "" {
		t.Errorf("blank device: got %q, %v", fs, err)
	}

	head[deviceHeadSize-1] = 1
	if fs, err := detectJFS2(head); err == nil {
		t.Errorf("unknown data: got %q and no error", fs)
	}

	// As mkfs on AIX 7.2 writes it.
	copy(head[32768:], "J2FS\x00\x00\x00\x02")
	if fs, err := detectJFS2(head); err != nil || fs != "jfs2" {
		t.Errorf("JFS2 superblock: got %q, %v", fs, err)
	}
}
