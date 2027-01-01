package driver

import (
	"slices"
	"testing"
)

func TestParseMountLines(t *testing.T) {
	// Realistic AIX /usr/sbin/mount output.
	input := `
node       mounted        mounted over  vfs       date           options
----       -------        ------------  ---       ----           -------
           /dev/hd4       /             jfs2      Nov 01 10:00   rw,log=/dev/hd8
           /dev/hd2       /usr          jfs2      Nov 01 10:00   rw,log=/dev/hd8
nfshost    /export/share  /nfs/share    nfs       Nov 01 10:01   ro
           /dev/fslv00    /data         jfs2      Nov 01 10:02   rw,log=INLINE
`
	entries := parseMountLines(input)

	// Expected: 4 entries
	if len(entries) != 4 {
		t.Fatalf("expected 4 entries, got %d: %+v", len(entries), entries)
	}

	cases := []struct{ device, mountpoint string }{
		{"/dev/hd4", "/"},
		{"/dev/hd2", "/usr"},
		{"/export/share", "/nfs/share"},
		{"/dev/fslv00", "/data"},
	}
	for i, tc := range cases {
		e := entries[i]
		if e.device != tc.device {
			t.Errorf("entries[%d].device=%q, want %q", i, e.device, tc.device)
		}
		if e.mountpoint != tc.mountpoint {
			t.Errorf("entries[%d].mountpoint=%q, want %q", i, e.mountpoint, tc.mountpoint)
		}
	}
}

func TestParseMountLines_Empty(t *testing.T) {
	input := `
node       mounted        mounted over  vfs       date           options
----       -------        ------------  ---       ----           -------
`
	entries := parseMountLines(input)
	if len(entries) != 0 {
		t.Errorf("expected 0 entries, got %d", len(entries))
	}
}

func TestParseMountLines_LocalOnly(t *testing.T) {
	// All local mounts (lines start with whitespace).
	input := `node       mounted        mounted over  vfs       date        options
----       -------        ------------  ---       ----        -------
           /dev/hd4       /             jfs2      Nov 01 10:00  rw
           /dev/hd2       /usr          jfs2      Nov 01 10:00  rw
`
	entries := parseMountLines(input)
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(entries))
	}
	if entries[0].device != "/dev/hd4" {
		t.Errorf("device[0]=%q, want /dev/hd4", entries[0].device)
	}
}

func TestStanza(t *testing.T) {
	const (
		target = "/var/lib/kubelet/pods/1/volumes/kubernetes.io~csi/pvc-1/mount"
		before = `* comment

/:
	dev		= /dev/hd4
	vfs		= jfs2
	mount		= automatic

/opt:
	dev		= /dev/hd10opt
	vfs		= jfs2
`
	)

	added := addStanza(before, target, "/dev/tv00000001")
	want := before + `
` + target + `:
	dev		= /dev/tv00000001
	vfs		= jfs2
	log		= INLINE
	mount		= false
	account		= false
`
	if added != want {
		t.Errorf("addStanza: got %q, want %q", added, want)
	}
	// A stanza that was left behind is replaced.
	if got := addStanza(added, target, "/dev/tv00000001"); got != want {
		t.Errorf("second addStanza: got %q, want %q", got, want)
	}
	if got := removeStanza(added, target); got != before {
		t.Errorf("removeStanza: got %q, want %q", got, before)
	}

	// Later stanzas stay.
	const after = "\n/data:\n\tdev\t\t= /dev/fslv00\n"
	if got := removeStanza(added+after, target); got != before+after {
		t.Errorf("removeStanza in the middle: got %q, want %q", got, before+after)
	}
	// A prefix of the mount point is another mount point.
	if got := removeStanza(added, target[:len(target)-1]); got != added {
		t.Errorf("removeStanza of an unknown mount point: got %q", got)
	}
}

func TestMountLookups(t *testing.T) {
	mounts := parseMountLines(`
  node       mounted        mounted over    vfs       date        options
-------- ---------------  ---------------  ------ ------------ ---------------
         /dev/hd4         /                jfs2   Jan 01 03:47 rw,log=/dev/hd8
         /dev/tv00000001  /m/1             jfs2   Jan 01 03:47 rw,log=INLINE
         /m/1             /pods/a          namefs Jan 01 03:47 rw
         /m/1             /pods/b          namefs Jan 01 03:47 ro
`)
	for mountpoint, want := range map[string]string{"/m/1": "/dev/tv00000001", "/pods/b": "/m/1", "/pods": "", "/pods/c": ""} {
		if got := mountSourceOf(mounts, mountpoint); got != want {
			t.Errorf("mountSourceOf(%q) = %q, want %q", mountpoint, got, want)
		}
	}
	for source, want := range map[string]string{"/dev/tv00000001": "/m/1", "/m/1": "/pods/a", "/pods/a": "", "/m": ""} {
		if got := mountpointOf(mounts, source); got != want {
			t.Errorf("mountpointOf(%q) = %q, want %q", source, got, want)
		}
	}
}

func TestBuildMountOptions(t *testing.T) {
	for _, tc := range []struct {
		readOnly       bool
		flags          []string
		volume, target []string
	}{
		{false, nil, []string{"rw", "log=INLINE"}, []string{"rw"}},
		{true, nil, []string{"rw", "log=INLINE"}, []string{"ro"}},
		{true, []string{"rw"}, []string{"rw", "log=INLINE"}, []string{"ro"}},
		{false, []string{"ro", "nosuid", "noatime", "nodev"}, []string{"rw", "log=INLINE", "noatime"}, []string{"ro", "nosuid", "nodev"}},
	} {
		volume, target := buildMountOptions(tc.readOnly, tc.flags)
		if !slices.Equal(volume, tc.volume) || !slices.Equal(target, tc.target) {
			t.Errorf("buildMountOptions(%v, %q) = %q, %q, want %q, %q", tc.readOnly, tc.flags, volume, target, tc.volume, tc.target)
		}
	}
}
