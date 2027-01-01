// Tests of the parsers for AIX command output. The output is from AIX 7.2.

package command

import (
	"slices"
	"strings"
	"testing"
)

// lsvgOutput returns the output of lsvg for a VG with the given limits, which
// differ per VG type.
func lsvgOutput(limits string) []byte {
	return []byte(`VOLUME GROUP:       tlvt                     VG IDENTIFIER:  0000000000000000000001a2cfd62f12
VG STATE:           active                   PP SIZE:        16 megabyte(s)
VG PERMISSION:      read/write               TOTAL PPs:      511 (8176 megabytes)
MAX LVs:            256                      FREE PPs:       500 (8000 megabytes)
LVs:                0                        USED PPs:       11 (176 megabytes)
OPEN LVs:           0                        QUORUM:         2 (Enabled)
TOTAL PVs:          1                        VG DESCRIPTORS: 2
STALE PVs:          0                        STALE PPs:      0
ACTIVE PVs:         1                        AUTO ON:        yes
` + limits + `LTG size (Dynamic): 256 kilobyte(s)          AUTO SYNC:      no
HOT SPARE:          no                       BB POLICY:      relocatable 
`)
}

const (
	originalLimits = `MAX PPs per VG:     32512                                     
MAX PPs per PV:     1016                     MAX PVs:        32
`
	// mkvg -t 4
	originalFactorLimits = `MAX PPs per VG:     32512                                     
MAX PPs per PV:     4064                     MAX PVs:        8
`
	bigLimits = `MAX PPs per VG:     130048                                    
MAX PPs per PV:     1016                     MAX PVs:        128
`
	// mkvg -B -t 4
	bigFactorLimits = `MAX PPs per VG:     130048                                    
MAX PPs per PV:     4064                     MAX PVs:        32
`
	scalableLimits = `MAX PPs per VG:     32768                    MAX PVs:        1024
`
)

func TestParseLsvgOutput(t *testing.T) {
	info, err := parseLsvgOutput(lsvgOutput(scalableLimits))
	if err != nil {
		t.Fatal(err)
	}
	if want := (lsvgInfo{name: "tlvt", ppSizeMiB: 16, totalPPs: 511, freePPs: 500}); info != want {
		t.Errorf("got %+v, want %+v", info, want)
	}

	for _, key := range []string{"VOLUME GROUP", "PP SIZE", "TOTAL PPs", "FREE PPs"} {
		out := strings.Replace(string(lsvgOutput(scalableLimits)), key, "OTHER", 1)
		if _, err := parseLsvgOutput([]byte(out)); err == nil {
			t.Errorf("no error without %s", key)
		}
	}
}

func TestCheckLsvgType(t *testing.T) {
	cases := []struct {
		name, limits, wantErr string
	}{
		{"scalable", scalableLimits, ""},
		{"big", bigLimits, ""},
		{"big with a factor", bigFactorLimits, ""},
		{"original", originalLimits, "original volume group"},
		{"original with a factor", originalFactorLimits, "original volume group"},
		{"no limits", "", "cannot determine"},
		{"no MAX PPs per VG", "MAX PVs:        32\n", "cannot determine"},
		{"unknown limits", "MAX PPs per VG:     4096                     MAX PVs:        64\n", "cannot determine"},
	}
	for _, tc := range cases {
		err := checkLsvgType(lsvgOutput(tc.limits))
		if tc.wantErr == "" {
			if err != nil {
				t.Errorf("%s: %v", tc.name, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("%s: got error %v, want %q", tc.name, err, tc.wantErr)
		}
	}
}

func TestParseLsvgL(t *testing.T) {
	const header = `tlvt:
LV NAME             TYPE       LPs     PPs     PVs  LV STATE      MOUNT POINT
`
	names, err := parseLsvgL([]byte(header + `tv00000001          jfs        4       4       1    open/syncd    N/A
hd5                 boot       1       1       1    closed/syncd  N/A
`))
	if want := []string{"tv00000001", "hd5"}; err != nil || !slices.Equal(names, want) {
		t.Errorf("got %q, %v, want %q", names, err, want)
	}
	if names, err := parseLsvgL([]byte(header)); err != nil || len(names) != 0 {
		t.Errorf("empty VG: got %q, %v", names, err)
	}
	if _, err := parseLsvgL(nil); err == nil {
		t.Error("no error for empty output")
	}
}

const testUID = "6ba7b810-9dad-11d1-80b4-00c04fd430c8"

// lslvOutput returns the output of lslv for a striped LV. The columns run into
// each other when a value is long.
func lslvOutput(name, mountPoint, label string) []byte {
	return []byte(`LOGICAL VOLUME:     ` + name + `             VOLUME GROUP:   tlvt
LV IDENTIFIER:      0000000000000000000001a2cfd7a2fd.2 PERMISSION:     read/write
VG STATE:           active/complete        LV STATE:       opened/syncd
TYPE:               jfs                    WRITE VERIFY:   off
MAX LPs:            512                    PP SIZE:        8 megabyte(s)
COPIES:             1                      SCHED POLICY:   striped
LPs:                4                      PPs:            4
STALE PPs:          0                      BB POLICY:      relocatable
INTER-POLICY:       maximum                RELOCATABLE:    no
INTRA-POLICY:       middle                 UPPER BOUND:    2
MOUNT POINT:        ` + mountPoint + ` LABEL:          ` + label + `
DEVICE UID:         0                      DEVICE GID:     0
DEVICE PERMISSIONS: 432                                    
MIRROR WRITE CONSISTENCY: on/ACTIVE                              
EACH LP COPY ON A SEPARATE PV ?: yes (superstrict)                      
Serialize IO ?:     NO                                     
INFINITE RETRY:     no                     PREFERRED READ: 0
STRIPE WIDTH:       2                                      
STRIPE SIZE:        64k                                    
DEVICESUBTYPE:      DS_LVZ                                        
COPY 1 MIRROR POOL: None                                   
`)
}

func TestParseLslvOutput(t *testing.T) {
	name := uidToAIXName(testUID)
	for _, mountPoint := range []string{
		"N/A                   ",
		"/var/lib/kubelet/pods/11111111-2222-3333-4444-555555555555/volumes/kubernetes.io~csi/pvc-1/mount",
	} {
		info, err := parseLslvOutput(lslvOutput(name, mountPoint, testUID))
		if err != nil {
			t.Fatal(err)
		}
		want := lslvInfo{
			name: name, vgName: "tlvt", label: testUID, deviceSubtype: "DS_LVZ",
			lps: 4, maxLPs: 512, ppSizeMiB: 8, stripeWidth: 2, attr: "-wn-ao----",
		}
		if info != want {
			t.Errorf("got %+v, want %+v", info, want)
		}
		if info.size() != 32<<20 {
			t.Errorf("size is %d", info.size())
		}
	}

	out := string(lslvOutput(name, "N/A", testUID))
	out = strings.Replace(out, "read/write", "read/only", 1)
	if info, err := parseLslvOutput([]byte(out)); err != nil || info.attr != "-rn-ao----" {
		t.Errorf("read-only LV: got attr %q, %v", info.attr, err)
	}
	for _, key := range []string{"LOGICAL VOLUME", "VOLUME GROUP", "\nLPs", "MAX LPs", "PP SIZE", "COPIES"} {
		if _, err := parseLslvOutput([]byte(strings.Replace(out, key, "\nOTHER", 1))); err == nil {
			t.Errorf("no error without %q", key)
		}
	}
}

func TestVolumeName(t *testing.T) {
	cases := []struct{ name, label, want string }{
		{uidToAIXName(testUID), testUID, testUID},
		{"test1", "test1", "test1"},
		{"hd4", "/", "hd4"},
		{"lv00", "None", "lv00"},
		// A copy of the label on a foreign LV does not make it the volume.
		{"lv00", testUID, "lv00"},
		// This LV was not zeroed yet.
		{uidToAIXName(testUID), incompleteLabelPrefix + testUID, uidToAIXName(testUID)},
	}
	for _, tc := range cases {
		info, err := parseLslvOutput(lslvOutput(tc.name, "N/A", tc.label))
		if err != nil {
			t.Fatal(err)
		}
		if got := info.volumeName(); got != tc.want {
			t.Errorf("LV %q with label %q: got %q, want %q", tc.name, tc.label, got, tc.want)
		}
	}
}

func TestLvAttrForAIX(t *testing.T) {
	cases := []struct {
		permission string
		copies     uint64
		lvState    string
		vgState    string
		wantType   byte
		wantPerm   byte
		wantOpen   byte
		wantHealth byte
	}{
		{"read/write", 1, "opened/syncd", "active/complete", '-', 'w', 'o', '-'},
		{"read/write", 1, "closed/syncd", "active/complete", '-', 'w', '-', '-'},
		{"read/only", 1, "closed/syncd", "active/complete", '-', 'r', '-', '-'},
		{"read/write", 2, "opened/syncd", "active/complete", 'm', 'w', 'o', '-'},
		{"read/write", 1, "opened/stale", "active/complete", '-', 'w', 'o', 'p'},
		{"read/write", 1, "opened/syncd", "active/partial", '-', 'w', 'o', 'p'},
	}
	for _, tc := range cases {
		attr := lvAttrForAIX(tc.permission, tc.copies, tc.lvState, tc.vgState)
		if len(attr) != 10 {
			t.Errorf("attr len=%d, want 10: %q", len(attr), attr)
			continue
		}
		if attr[0] != tc.wantType {
			t.Errorf("type %q: got %c, want %c", tc.lvState, attr[0], tc.wantType)
		}
		if attr[1] != tc.wantPerm {
			t.Errorf("perm %q: got %c, want %c", tc.permission, attr[1], tc.wantPerm)
		}
		if attr[5] != tc.wantOpen {
			t.Errorf("open %q: got %c, want %c", tc.lvState, attr[5], tc.wantOpen)
		}
		if attr[8] != tc.wantHealth {
			t.Errorf("health %q/%q: got %c, want %c", tc.lvState, tc.vgState, attr[8], tc.wantHealth)
		}
	}
}

func TestUIDToAIXName(t *testing.T) {
	uid := "6ba7b810-9dad-11d1-80b4-00c04fd430c8"
	name := uidToAIXName(uid)
	if len(name) > 15 {
		t.Errorf("name too long: %q (%d chars)", name, len(name))
	}
	if !strings.HasPrefix(name, "tv") {
		t.Errorf("name should start with 'tv': %q", name)
	}
	// Deterministic: same input → same output.
	if uidToAIXName(uid) != name {
		t.Error("uidToAIXName is not deterministic")
	}
	// Different UID → different name (collision resistance).
	uid2 := "6ba7b811-9dad-11d1-80b4-00c04fd430c8"
	if uidToAIXName(uid2) == name {
		t.Errorf("collision between %q and %q", uid, uid2)
	}
}

func TestNormaliseStripeSize(t *testing.T) {
	cases := []struct{ in, want string }{
		{"64k", "64K"},
		{"64K", "64K"},
		{"128m", "128M"},
		{"", ""},
		{"1g", "1G"},
		{"64", "64K"}, // the default unit of lvcreate
	}
	for _, tc := range cases {
		got := normaliseStripeSize(tc.in)
		if got != tc.want {
			t.Errorf("normaliseStripeSize(%q)=%q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestMklvFlags(t *testing.T) {
	cases := []struct {
		stripe     uint
		stripeSize string
		options    []string
		want       []string
		wantWidth  uint64
	}{
		{0, "", nil, nil, 1},
		{1, "64K", nil, nil, 1},
		{2, "", nil, []string{"-C", "2", "-S", "64K"}, 2},
		{3, "128", []string{"-v", "y"}, []string{"-C", "3", "-S", "128K", "-v", "y"}, 3},
		{0, "", []string{"-C", "4", "-S", "4K"}, []string{"-C", "4", "-S", "4K"}, 4},
		{0, "", []string{"-C4", "-S4K"}, []string{"-C4", "-S4K"}, 4},
	}
	for _, tc := range cases {
		got := mklvFlags(tc.stripe, tc.stripeSize, tc.options)
		if !slices.Equal(got, tc.want) {
			t.Errorf("mklvFlags(%d, %q, %q)=%q, want %q", tc.stripe, tc.stripeSize, tc.options, got, tc.want)
		}
		if width := mklvStripeWidth(got); width != tc.wantWidth {
			t.Errorf("mklvStripeWidth(%q)=%d, want %d", got, width, tc.wantWidth)
		}
	}
}

func TestBytesToLPs(t *testing.T) {
	cases := []struct {
		sizeBytes, ppSizeMiB, stripeWidth, want uint64
	}{
		{64 << 20, 64, 0, 1},
		{64<<20 + 1, 64, 1, 2},
		{128 << 20, 64, 1, 2},
		{0, 64, 1, 0},
		{1, 64, 1, 1},
		{3 * 64 << 20, 64, 2, 4},
		{4 * 64 << 20, 64, 2, 4},
	}
	for _, tc := range cases {
		if got := bytesToLPs(tc.sizeBytes, tc.ppSizeMiB, tc.stripeWidth); got != tc.want {
			t.Errorf("bytesToLPs(%d, %d, %d)=%d, want %d", tc.sizeBytes, tc.ppSizeMiB, tc.stripeWidth, got, tc.want)
		}
	}
}

func TestMklvPhysicalVolumes(t *testing.T) {
	got, err := mklvPhysicalVolumes([]string{"hdisk3", "/dev/hdisk4"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "hdisk3" || got[1] != "hdisk4" {
		t.Errorf("got %q", got)
	}
	if got, err := mklvPhysicalVolumes(nil); err != nil || len(got) != 0 {
		t.Errorf("no PVs: got %q, %v", got, err)
	}
	for _, pv := range []string{"@fast", "", "/dev/", "/dev/mapper/x"} {
		if _, err := mklvPhysicalVolumes([]string{pv}); err == nil {
			t.Errorf("%q was accepted", pv)
		}
	}
}
