//go:build aix

package filesystem

import (
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// DetectFilesystem returns "jfs2" if the device has a JFS2 file system, "" if
// its head is blank, and an error if it has other data.
func DetectFilesystem(device string) (string, error) {
	f, err := os.Open(device)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()

	head := make([]byte, deviceHeadSize)
	if _, err := io.ReadFull(f, head); err != nil {
		return "", fmt.Errorf("read %s: %w", device, err)
	}
	fs, err := detectJFS2(head)
	if err != nil {
		return "", fmt.Errorf("%s: %w", device, err)
	}
	return fs, nil
}

type temporaryer interface {
	Temporary() bool
}

// Stat wraps unix.Stat to handle EINTR.
func Stat(path string, stat *unix.Stat_t) error {
	for {
		err := unix.Stat(path, stat)
		if err == nil {
			return nil
		}
		if e, ok := err.(temporaryer); ok && e.Temporary() {
			continue
		}
		return err
	}
}

// Mknod wraps unix.Mknod to handle EINTR.
func Mknod(path string, mode uint32, dev int) error {
	for {
		err := unix.Mknod(path, mode, dev)
		if err == nil {
			return nil
		}
		if e, ok := err.(temporaryer); ok && e.Temporary() {
			continue
		}
		return err
	}
}

// Statfs wraps unix.Statfs to handle EINTR.
func Statfs(path string, buf *unix.Statfs_t) error {
	for {
		err := unix.Statfs(path, buf)
		if err == nil {
			return nil
		}
		if e, ok := err.(temporaryer); ok && e.Temporary() {
			continue
		}
		return err
	}
}
