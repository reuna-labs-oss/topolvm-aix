//go:build aix

// The CSI node service on AIX.
//
// Differences from Linux:
//
//   - The only file system is JFS2, with its log inline.
//   - AIX mounts a device only once. So the file system is mounted below
//     volumeMountDir, and each target path is a namefs (bind) mount of that.
//   - There is no k8s.io/mount-utils: the commands of AIX are run directly.
//   - A raw block volume is a device node at the target path, because AIX
//     cannot bind-mount a device.

package driver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"github.com/topolvm/topolvm"
	"github.com/topolvm/topolvm/internal/driver/internal/k8s"
	"github.com/topolvm/topolvm/internal/filesystem"
	"github.com/topolvm/topolvm/internal/lvmd/command"
	"github.com/topolvm/topolvm/pkg/lvmd/proto"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/manager"
)

var nodeLogger = ctrl.Log.WithName("driver").WithName("node")

// NodeServerSettings is used to configure the node server.
type NodeServerSettings struct {
	// VolumeHealth makes the node server report the volume condition in
	// NodeGetVolumeStats and advertise the VOLUME_CONDITION capability.
	VolumeHealth bool
}

// NewNodeServer returns a new NodeServer for AIX.
func NewNodeServer(nodeName string, vgServiceClient proto.VGServiceClient, lvServiceClient proto.LVServiceClient, mgr manager.Manager, settings NodeServerSettings) (csi.NodeServer, error) {
	lvService, err := k8s.NewLogicalVolumeService(mgr)
	if err != nil {
		return nil, err
	}

	return &nodeServer{
		server: &nodeServerNoLocked{
			nodeName:     nodeName,
			client:       vgServiceClient,
			lvService:    lvServiceClient,
			k8sLVService: lvService,
			volumeHealth: settings.VolumeHealth,
		},
	}, nil
}

// nodeServer wraps nodeServerNoLocked with a global mutex.
type nodeServer struct {
	csi.UnimplementedNodeServer
	mu     sync.Mutex
	server *nodeServerNoLocked
}

func (s *nodeServer) NodePublishVolume(ctx context.Context, req *csi.NodePublishVolumeRequest) (*csi.NodePublishVolumeResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.server.NodePublishVolume(ctx, req)
}

func (s *nodeServer) NodeUnpublishVolume(ctx context.Context, req *csi.NodeUnpublishVolumeRequest) (*csi.NodeUnpublishVolumeResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.server.NodeUnpublishVolume(ctx, req)
}

func (s *nodeServer) NodeGetVolumeStats(ctx context.Context, req *csi.NodeGetVolumeStatsRequest) (*csi.NodeGetVolumeStatsResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.server.NodeGetVolumeStats(ctx, req)
}

func (s *nodeServer) NodeExpandVolume(ctx context.Context, req *csi.NodeExpandVolumeRequest) (*csi.NodeExpandVolumeResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.server.NodeExpandVolume(ctx, req)
}

func (s *nodeServer) NodeGetCapabilities(ctx context.Context, req *csi.NodeGetCapabilitiesRequest) (*csi.NodeGetCapabilitiesResponse, error) {
	return s.server.NodeGetCapabilities(ctx, req)
}

func (s *nodeServer) NodeGetInfo(ctx context.Context, req *csi.NodeGetInfoRequest) (*csi.NodeGetInfoResponse, error) {
	return s.server.NodeGetInfo(ctx, req)
}

// nodeServerNoLocked is the actual implementation.
type nodeServerNoLocked struct {
	csi.UnimplementedNodeServer

	nodeName     string
	client       proto.VGServiceClient
	lvService    proto.LVServiceClient
	k8sLVService *k8s.LogicalVolumeService
	volumeHealth bool
}

func (s *nodeServerNoLocked) NodePublishVolume(ctx context.Context, req *csi.NodePublishVolumeRequest) (*csi.NodePublishVolumeResponse, error) {
	volumeContext := req.GetVolumeContext()
	volumeID := req.GetVolumeId()

	nodeLogger.Info("NodePublishVolume called",
		"volume_id", volumeID,
		"target_path", req.GetTargetPath(),
		"volume_capability", req.GetVolumeCapability(),
		"read_only", req.GetReadonly(),
		"volume_context", volumeContext)

	if len(volumeID) == 0 {
		return nil, status.Error(codes.InvalidArgument, "no volume_id is provided")
	}
	if len(req.GetTargetPath()) == 0 {
		return nil, status.Error(codes.InvalidArgument, "no target_path is provided")
	}
	if req.GetVolumeCapability() == nil {
		return nil, status.Error(codes.InvalidArgument, "no volume_capability is provided")
	}

	isBlockVol := req.GetVolumeCapability().GetBlock() != nil
	isFsVol := req.GetVolumeCapability().GetMount() != nil
	if !isBlockVol && !isFsVol {
		return nil, status.Errorf(codes.InvalidArgument, "no supported volume capability: %v", req.GetVolumeCapability())
	}

	accessMode := req.GetVolumeCapability().GetAccessMode().GetMode()
	if accessMode != csi.VolumeCapability_AccessMode_SINGLE_NODE_WRITER {
		modeName := csi.VolumeCapability_AccessMode_Mode_name[int32(accessMode)]
		return nil, status.Errorf(codes.FailedPrecondition, "unsupported access mode: %s (%d)", modeName, accessMode)
	}

	lv, err := s.getLv(ctx, volumeID)
	if err != nil {
		return nil, err
	}

	if isBlockVol {
		err = s.nodePublishBlockVolume(req, lv)
	} else {
		err = s.nodePublishFilesystemVolume(req, lv)
	}
	if err != nil {
		return nil, err
	}
	return &csi.NodePublishVolumeResponse{}, nil
}

func (s *nodeServerNoLocked) nodePublishFilesystemVolume(req *csi.NodePublishVolumeRequest, lv *proto.LogicalVolume) error {
	mountOption := req.GetVolumeCapability().GetMount()
	if mountOption.FsType == "" {
		mountOption.FsType = "jfs2"
	}
	// AIX only supports JFS2.
	if mountOption.FsType != "jfs2" {
		return status.Errorf(codes.InvalidArgument,
			"unsupported fstype %q on AIX; only jfs2 is supported", mountOption.FsType)
	}

	targetPath := req.GetTargetPath()
	if err := os.MkdirAll(targetPath, 0755); err != nil {
		return status.Errorf(codes.Internal, "mkdir failed: target=%s, error=%v", targetPath, err)
	}

	// Detect existing filesystem (JFS2 superblock check or blank).
	fsType, err := filesystem.DetectFilesystem(lv.GetPath())
	if err != nil {
		return status.Errorf(codes.Internal, "filesystem check failed: volume=%s, error=%v", req.GetVolumeId(), err)
	}
	if fsType == "" {
		if err := formatJFS2(lv.GetPath()); err != nil {
			return status.Errorf(codes.Internal, "mkfs jfs2 failed: volume=%s, error=%v", req.GetVolumeId(), err)
		}
	}

	mounts, err := listMounts()
	if err != nil {
		return status.Errorf(codes.Internal, "mount check failed: target=%s, error=%v", targetPath, err)
	}
	volumeOpts, targetOpts := buildMountOptions(req.GetReadonly(), mountOption.MountFlags)

	volumeMount := mountpointOf(mounts, lv.GetPath())
	if volumeMount == "" {
		volumeMount = volumeMountPath(req.GetVolumeId())
		// Only root may reach the file system past the options of the target path.
		if err := os.MkdirAll(filepath.Dir(volumeMount), 0700); err != nil {
			return status.Errorf(codes.Internal, "mkdir failed: %v", err)
		}
		if err := os.MkdirAll(volumeMount, 0755); err != nil {
			return status.Errorf(codes.Internal, "mkdir failed: %v", err)
		}
		if err := mount("jfs2", lv.GetPath(), volumeMount, volumeOpts); err != nil {
			return status.Errorf(codes.Internal, "mount failed: volume=%s, error=%v", req.GetVolumeId(), err)
		}
	}
	if err := growJFS2(lv, volumeMount); err != nil {
		return status.Errorf(codes.Internal, "failed to resize filesystem %s (mounted at: %s): %v", req.GetVolumeId(), volumeMount, err)
	}

	switch source := mountSourceOf(mounts, targetPath); source {
	case volumeMount, lv.GetPath():
	case "":
		if !req.GetReadonly() {
			if err := os.Chmod(volumeMount, 0777|os.ModeSetgid); err != nil {
				return status.Errorf(codes.Internal, "chmod 2777 failed: volume=%s, error=%v", req.GetVolumeId(), err)
			}
		}
		if err := mount("namefs", volumeMount, targetPath, targetOpts); err != nil {
			return status.Errorf(codes.Internal, "mount failed: volume=%s, error=%v", req.GetVolumeId(), err)
		}
	default:
		return status.Errorf(codes.Internal, "%s is already mounted at %s", source, targetPath)
	}

	nodeLogger.Info("NodePublishVolume(fs) succeeded",
		"volume_id", req.GetVolumeId(), "target_path", targetPath)
	return nil
}

// runCommand runs an AIX command and returns its output, which it puts in the
// error too.
func runCommand(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// formatJFS2 creates a JFS2 file system with an inline log. mkfs asks for no
// confirmation when it has no terminal.
func formatJFS2(dev string) error {
	_, err := runCommand("/usr/sbin/mkfs", "-V", "jfs2", "-o", "log=INLINE", dev)
	return err
}

func mount(vfs, source, dir string, opts []string) error {
	_, err := runCommand("/usr/sbin/mount", "-v", vfs, "-o", strings.Join(opts, ","), source, dir)
	return err
}

func unmount(dir string) error {
	_, err := runCommand("/usr/sbin/umount", dir)
	return err
}

// volumeMountDir has the mount points of the file systems of the volumes.
const volumeMountDir = "/var/topolvm/mounts"

func volumeMountPath(volumeID string) string {
	return filepath.Join(volumeMountDir, filepath.Base(volumeID))
}

// unmountVolume unmounts the file system of a volume if no target path uses it.
func unmountVolume(volumeID string) error {
	mounts, err := listMounts()
	if err != nil {
		return err
	}
	dir := volumeMountPath(volumeID)
	if mountSourceOf(mounts, dir) != "" {
		if mountpointOf(mounts, dir) != "" {
			return nil
		}
		if err := unmount(dir); err != nil {
			return err
		}
	}
	if err := os.Remove(dir); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

const filesystemsFile = "/etc/filesystems"

// growJFS2 grows the file system of lv, mounted at mountpoint, to the size of
// lv.
func growJFS2(lv *proto.LogicalVolume, mountpoint string) error {
	size, err := filesystemSize(mountpoint)
	if err != nil {
		return err
	}
	if size >= lv.GetSizeBytes() {
		return nil
	}

	// chfs finds a file system only by its stanza in /etc/filesystems.
	if err := editFilesystems(func(content string) string {
		return addStanza(content, mountpoint, lv.GetPath())
	}); err != nil {
		return err
	}
	_, chfsErr := runCommand("/usr/sbin/chfs", "-a", fmt.Sprintf("size=%d", lv.GetSizeBytes()/512), mountpoint)
	if err := editFilesystems(func(content string) string {
		return removeStanza(content, mountpoint)
	}); err != nil {
		nodeLogger.Error(err, "failed to remove the stanza", "file", filesystemsFile, "mountpoint", mountpoint)
	}
	if chfsErr != nil {
		return chfsErr
	}

	size, err = filesystemSize(mountpoint)
	if err != nil {
		return err
	}
	if size < lv.GetSizeBytes() {
		return fmt.Errorf("the file system has %d bytes after chfs, but the volume has %d", size, lv.GetSizeBytes())
	}
	return nil
}

// filesystemSize returns the size in bytes of the file system at path,
// including its inline log: for a JFS2 that fills its LV, the size of the LV.
func filesystemSize(path string) (int64, error) {
	var sfs unix.Statfs_t
	if err := filesystem.Statfs(path, &sfs); err != nil {
		return 0, fmt.Errorf("statfs %s: %w", path, err)
	}
	return int64(sfs.Blocks) * int64(sfs.Bsize), nil
}

// editFilesystems replaces the content of /etc/filesystems with edit(content).
// There is no lock for the file, and others edit it too, such as mkwpar. So it
// starts again if the file changed in the meantime.
func editFilesystems(edit func(string) string) error {
	content, err := os.ReadFile(filesystemsFile)
	if err != nil {
		return err
	}
	edited := edit(string(content))
	if edited == string(content) {
		return nil
	}

	var st unix.Stat_t
	if err := filesystem.Stat(filesystemsFile, &st); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(filesystemsFile), ".filesystems.topolvm")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.WriteString(edited)
	if err := errors.Join(
		err,
		f.Chown(int(st.Uid), int(st.Gid)),
		f.Chmod(os.FileMode(st.Mode&0777)),
		f.Sync(),
		f.Close(),
	); err != nil {
		return err
	}
	current, err := os.ReadFile(filesystemsFile)
	if err != nil {
		return err
	}
	if !bytes.Equal(current, content) {
		return editFilesystems(edit)
	}
	return os.Rename(f.Name(), filesystemsFile)
}

// nodePublishBlockVolume creates a node of the character device of lv at the
// target path. AIX does not buffer the I/O of the character device.
func (s *nodeServerNoLocked) nodePublishBlockVolume(req *csi.NodePublishVolumeRequest, lv *proto.LogicalVolume) error {
	if req.GetReadonly() {
		return status.Error(codes.InvalidArgument,
			"read-only raw block volumes are not supported on AIX: a device node does not restrict root")
	}

	targetPath := req.GetTargetPath()
	if err := os.MkdirAll(filepath.Dir(targetPath), 0755); err != nil {
		return status.Errorf(codes.Internal, "mkdir failed for %s: %v", filepath.Dir(targetPath), err)
	}

	// The character device of /dev/<lv> is /dev/r<lv>.
	charDev := filepath.Join(filepath.Dir(lv.GetPath()), "r"+filepath.Base(lv.GetPath()))
	var dev, target unix.Stat_t
	if err := filesystem.Stat(charDev, &dev); err != nil {
		return status.Errorf(codes.Internal, "stat %s failed: %v", charDev, err)
	}

	err := filesystem.Mknod(targetPath, dev.Mode, int(dev.Rdev))
	if errors.Is(err, unix.EEXIST) {
		if err := filesystem.Stat(targetPath, &target); err != nil {
			return status.Errorf(codes.Internal, "stat %s failed: %v", targetPath, err)
		}
		if target.Mode&unix.S_IFMT != unix.S_IFCHR || target.Rdev != dev.Rdev {
			return status.Errorf(codes.Internal, "%s exists and is not the device of volume %s", targetPath, req.GetVolumeId())
		}
	} else if err != nil {
		return status.Errorf(codes.Internal, "mknod %s failed: %v", targetPath, err)
	}

	if err := os.Lchown(targetPath, int(dev.Uid), int(dev.Gid)); err != nil {
		return status.Errorf(codes.Internal, "chown %s failed: %v", targetPath, err)
	}
	// mknod applies the umask.
	if err := os.Chmod(targetPath, os.FileMode(dev.Mode&0777)); err != nil {
		return status.Errorf(codes.Internal, "chmod %s failed: %v", targetPath, err)
	}

	nodeLogger.Info("NodePublishVolume(block) succeeded",
		"volume_id", req.GetVolumeId(), "target_path", targetPath)
	return nil
}

func (s *nodeServerNoLocked) NodeUnpublishVolume(ctx context.Context, req *csi.NodeUnpublishVolumeRequest) (*csi.NodeUnpublishVolumeResponse, error) {
	volumeID := req.GetVolumeId()
	targetPath := req.GetTargetPath()
	nodeLogger.Info("NodeUnpublishVolume called", "volume_id", volumeID, "target_path", targetPath)

	if len(volumeID) == 0 {
		return nil, status.Error(codes.InvalidArgument, "no volume_id is provided")
	}
	if len(targetPath) == 0 {
		return nil, status.Error(codes.InvalidArgument, "no target_path is provided")
	}

	info, err := os.Stat(targetPath)
	if os.IsNotExist(err) {
		_ = os.Remove(filepath.Join(topolvm.LegacyDeviceDirectory, volumeID))
		// An earlier call may have failed after it removed the target path.
		if err := unmountVolume(volumeID); err != nil {
			return nil, status.Errorf(codes.Internal, "unmount failed for volume %s: %v", volumeID, err)
		}
		return &csi.NodeUnpublishVolumeResponse{}, nil
	} else if err != nil {
		return nil, status.Errorf(codes.Internal, "stat failed for %s: %v", targetPath, err)
	}

	if info.IsDir() {
		// Nothing is mounted if NodePublishVolume failed.
		mounts, err := listMounts()
		if err != nil {
			return nil, status.Errorf(codes.Internal, "mount check failed: target=%s, error=%v", targetPath, err)
		}
		if mountSourceOf(mounts, targetPath) != "" {
			if err := unmount(targetPath); err != nil {
				return nil, status.Errorf(codes.Internal, "unmount failed for %s: %v", targetPath, err)
			}
		}
		if err := os.Remove(targetPath); err != nil && !os.IsNotExist(err) {
			return nil, status.Errorf(codes.Internal, "remove dir failed for %s: %v", targetPath, err)
		}
		if err := unmountVolume(volumeID); err != nil {
			return nil, status.Errorf(codes.Internal, "unmount failed for volume %s: %v", volumeID, err)
		}
	} else {
		// Raw device node: just remove the file.
		if err := os.Remove(targetPath); err != nil && !os.IsNotExist(err) {
			return nil, status.Errorf(codes.Internal, "remove failed for %s: %v", targetPath, err)
		}
	}

	nodeLogger.Info("NodeUnpublishVolume succeeded", "volume_id", volumeID, "target_path", targetPath)
	return &csi.NodeUnpublishVolumeResponse{}, nil
}

func (s *nodeServerNoLocked) NodeGetVolumeStats(ctx context.Context, req *csi.NodeGetVolumeStatsRequest) (*csi.NodeGetVolumeStatsResponse, error) {
	volumeID := req.GetVolumeId()
	volumePath := req.GetVolumePath()
	nodeLogger.Info("NodeGetVolumeStats called", "volume_id", volumeID, "volume_path", volumePath)

	if len(volumeID) == 0 {
		return nil, status.Error(codes.InvalidArgument, "no volume_id is provided")
	}
	if len(volumePath) == 0 {
		return nil, status.Error(codes.InvalidArgument, "no volume_path is provided")
	}

	var st unix.Stat_t
	switch err := filesystem.Stat(volumePath, &st); {
	case errors.Is(err, unix.ENOENT):
		return nil, status.Error(codes.NotFound, "Volume is not found at "+volumePath)
	case err == nil:
	default:
		return nil, status.Errorf(codes.Internal, "stat on %s was failed: %v", volumePath, err)
	}

	if (st.Mode&unix.S_IFMT) == unix.S_IFBLK || (st.Mode&unix.S_IFMT) == unix.S_IFCHR {
		// Seeking to the end of a device of an LV returns 0 on AIX.
		lv, err := s.getLv(ctx, volumeID)
		if err != nil {
			return nil, err
		}
		return &csi.NodeGetVolumeStatsResponse{
			Usage: []*csi.VolumeUsage{{Total: lv.GetSizeBytes(), Unit: csi.VolumeUsage_BYTES}},
		}, nil
	}

	if st.Mode&unix.S_IFDIR == 0 {
		return nil, status.Errorf(codes.Internal, "invalid mode bits for %s: %d", volumePath, st.Mode)
	}

	var sfs unix.Statfs_t
	if err := filesystem.Statfs(volumePath, &sfs); err != nil {
		return nil, status.Errorf(codes.Internal, "statfs on %s was failed: %v", volumePath, err)
	}

	// AIX has no f_frsize. f_blocks is in units of f_bsize.
	blockSize := int64(sfs.Bsize)

	var usage []*csi.VolumeUsage
	if sfs.Blocks > 0 {
		usage = append(usage, &csi.VolumeUsage{
			Unit:      csi.VolumeUsage_BYTES,
			Total:     int64(sfs.Blocks) * blockSize,
			Used:      int64(sfs.Blocks-sfs.Bfree) * blockSize,
			Available: int64(sfs.Bavail) * blockSize,
		})
	}
	if sfs.Files > 0 {
		usage = append(usage, &csi.VolumeUsage{
			Unit:      csi.VolumeUsage_INODES,
			Total:     int64(sfs.Files),
			Used:      int64(sfs.Files - sfs.Ffree),
			Available: int64(sfs.Ffree),
		})
	}

	// No need to run lsvg/lslv for VolumeCondition when it is disabled.
	if !s.volumeHealth {
		return &csi.NodeGetVolumeStatsResponse{Usage: usage}, nil
	}

	lv, err := s.getLv(ctx, volumeID)
	if err != nil {
		return nil, err
	}

	volumeCondition, err := getVolumeCondition(lv)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}

	return &csi.NodeGetVolumeStatsResponse{Usage: usage, VolumeCondition: volumeCondition}, nil
}

func (s *nodeServerNoLocked) NodeExpandVolume(ctx context.Context, req *csi.NodeExpandVolumeRequest) (*csi.NodeExpandVolumeResponse, error) {
	volumeID := req.GetVolumeId()
	volumePath := req.GetVolumePath()
	logger := nodeLogger.WithValues("volume_id", volumeID, "volume_path", volumePath)
	logger.Info("NodeExpandVolume called")

	if len(volumeID) == 0 {
		return nil, status.Error(codes.InvalidArgument, "no volume_id is provided")
	}
	if len(volumePath) == 0 {
		return nil, status.Error(codes.InvalidArgument, "no volume_path is provided")
	}

	_, err := convertRequestCapacityBytes(
		req.GetCapacityRange().GetRequiredBytes(),
		req.GetCapacityRange().GetLimitBytes(),
	)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}

	if isBlock := req.GetVolumeCapability().GetBlock() != nil; isBlock {
		logger.Info("NodeExpandVolume(block) is skipped")
		return &csi.NodeExpandVolumeResponse{}, nil
	}

	lvr, err := s.k8sLVService.GetVolume(ctx, volumeID)
	deviceClass := topolvm.DefaultDeviceClassName
	if err == nil {
		deviceClass = lvr.Spec.DeviceClass
	} else if !errors.Is(err, k8s.ErrVolumeNotFound) {
		return nil, err
	}
	lv, err := s.getLvFromContext(ctx, deviceClass, volumeID)
	if err != nil {
		return nil, err
	}
	if lv == nil {
		return nil, status.Errorf(codes.NotFound, "failed to find LV: %s", volumeID)
	}

	mounts, err := listMounts()
	if err != nil {
		return nil, status.Errorf(codes.Internal, "mount check failed: target=%s, error=%v", volumePath, err)
	}
	volumeMount := mountpointOf(mounts, lv.GetPath())
	if source := mountSourceOf(mounts, volumePath); source == "" || (source != volumeMount && source != lv.GetPath()) {
		return nil, status.Errorf(codes.Internal, "filesystem %s is not mounted at %s", volumeID, volumePath)
	}
	logger.Info("triggering filesystem resize", "device", lv.GetPath())
	if err := growJFS2(lv, volumeMount); err != nil {
		return nil, status.Errorf(codes.Internal, "failed to resize filesystem %s (mounted at: %s): %v", volumeID, volumeMount, err)
	}

	logger.Info("NodeExpandVolume(fs) succeeded")
	return &csi.NodeExpandVolumeResponse{}, nil
}

func (s *nodeServerNoLocked) NodeGetCapabilities(_ context.Context, _ *csi.NodeGetCapabilitiesRequest) (*csi.NodeGetCapabilitiesResponse, error) {
	capabilities := []csi.NodeServiceCapability_RPC_Type{
		csi.NodeServiceCapability_RPC_GET_VOLUME_STATS,
		csi.NodeServiceCapability_RPC_EXPAND_VOLUME,
	}
	if s.volumeHealth {
		capabilities = append(capabilities, csi.NodeServiceCapability_RPC_VOLUME_CONDITION)
	}
	csiCaps := make([]*csi.NodeServiceCapability, len(capabilities))
	for i, c := range capabilities {
		csiCaps[i] = &csi.NodeServiceCapability{
			Type: &csi.NodeServiceCapability_Rpc{
				Rpc: &csi.NodeServiceCapability_RPC{Type: c},
			},
		}
	}
	return &csi.NodeGetCapabilitiesResponse{Capabilities: csiCaps}, nil
}

func (s *nodeServerNoLocked) NodeGetInfo(_ context.Context, _ *csi.NodeGetInfoRequest) (*csi.NodeGetInfoResponse, error) {
	return &csi.NodeGetInfoResponse{
		NodeId: s.nodeName,
		AccessibleTopology: &csi.Topology{
			Segments: map[string]string{
				topolvm.GetTopologyNodeKey(): s.nodeName,
			},
		},
	}, nil
}

func (s *nodeServerNoLocked) findVolumeByID(listResp *proto.GetLVListResponse, name string) *proto.LogicalVolume {
	for _, v := range listResp.Volumes {
		if v.Name == name {
			return v
		}
	}
	return nil
}

// getLv returns the LV of a volume, or a NotFound error.
func (s *nodeServerNoLocked) getLv(ctx context.Context, volumeID string) (*proto.LogicalVolume, error) {
	lvr, err := s.k8sLVService.GetVolume(ctx, volumeID)
	if err != nil {
		return nil, err
	}
	lv, err := s.getLvFromContext(ctx, lvr.Spec.DeviceClass, volumeID)
	if err != nil {
		return nil, err
	}
	if lv == nil {
		return nil, status.Errorf(codes.NotFound, "failed to find LV: %s", volumeID)
	}
	return lv, nil
}

func (s *nodeServerNoLocked) getLvFromContext(ctx context.Context, deviceClass, volumeID string) (*proto.LogicalVolume, error) {
	listResp, err := s.client.GetLVList(ctx, &proto.GetLVListRequest{DeviceClass: deviceClass})
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to list LV: %v", err)
	}
	return s.findVolumeByID(listResp, volumeID), nil
}

func listMounts() ([]mountEntry, error) {
	out, err := runCommand("/usr/sbin/mount")
	if err != nil {
		return nil, err
	}
	return parseMountLines(out), nil
}

// getVolumeCondition converts the LV attr string into a CSI VolumeCondition.
func getVolumeCondition(lv *proto.LogicalVolume) (*csi.VolumeCondition, error) {
	attr, err := command.ParsedLVAttr(lv.GetAttr())
	if err != nil {
		return nil, fmt.Errorf("failed to parse attributes returned from logical volume service: %w", err)
	}
	var vc csi.VolumeCondition
	if err := attr.VerifyHealth(); err != nil {
		vc = csi.VolumeCondition{Abnormal: true, Message: err.Error()}
	} else {
		vc = csi.VolumeCondition{Abnormal: false, Message: "volume is healthy and operating normally"}
	}
	return &vc, nil
}
