# TopoLVM on AIX nodes

`lvmd` and `topolvm-node` can run on an AIX node (ppc64) of a cluster whose control plane is Linux.
The Helm chart installs everything else, but nothing on the AIX node: its images are only for Linux.

This was tested on AIX 7.2 TL4 in a virtual machine, with both programs, a scalable and a big volume group and a stand-in for the Kubernetes API.
A test in a real cluster has not been done yet.
In particular, the kubelet does not find the plugin by itself: the plugin registration for AIX is worked on in another repository.

## Requirements

A scalable volume group:

```console
# mkvg -S -y myvg hdisk1
```

A big one (`mkvg -B`) works too.
`lvmd` does not start with an original volume group, where the first block of every logical volume holds its control block and not data.
`rootvg` of the test machine was one.

## Build

```console
$ CGO_ENABLED=0 GOOS=aix GOARCH=ppc64 go build ./cmd/hypertopolvm
```

Copy `hypertopolvm` to the AIX node. It contains both programs.

## Run lvmd

AIX has no `/run`, so the sockets need another directory. `/etc/topolvm/lvmd.yaml`:

```yaml
socket-name: /var/topolvm/lvmd.sock
device-classes:
  - name: aix
    volume-group: myvg
    spare-gb: 1
    default: true
```

```console
# mkdir -p /var/topolvm
# hypertopolvm lvmd --config /etc/topolvm/lvmd.yaml
```

The [settings of lvmd](lvmd.md#config-file-format) mean on AIX:

- `stripe` and `stripe-size` become the options `-C` and `-S` of `mklv`. The size of the volume is rounded up to a multiple of the stripes.
- `lvcreate-options`, and `options` of an lvcreate-option-class, are options for `mklv`, such as `["-C", "2", "-S", "64K"]`.
- `physical-volumes` takes names such as `hdisk1`. There are no tags.
- `type: thin` is refused.
- `lvm-command-prefix` has no effect.

## Run topolvm-node

Start it after `lvmd`: it stops if it cannot connect. It needs a kubeconfig with the permissions of the service account of the chart's `topolvm-node`.

```console
# mkdir -p /var/lib/kubelet/plugins/topolvm.io/node
# KUBECONFIG=/etc/topolvm/kubeconfig NODE_NAME=<name of the node> hypertopolvm topolvm-node \
    --lvmd-socket /var/topolvm/lvmd.sock \
    --csi-socket /var/lib/kubelet/plugins/topolvm.io/node/csi-topolvm.sock
```

Both programs run as root in the foreground.

## Chart values

The DaemonSets of the chart must not select the AIX node, and the AIX node accepts only the file system `jfs2`, while the default StorageClass of the chart has `xfs`. So add a StorageClass:

```yaml
lvmd:
  nodeSelector:
    kubernetes.io/os: linux
node:
  nodeSelector:
    kubernetes.io/os: linux
storageClasses:
  - name: topolvm-provisioner
    storageClass:
      fsType: xfs
      volumeBindingMode: WaitForFirstConsumer
      allowVolumeExpansion: true
  - name: topolvm-aix
    storageClass:
      fsType: jfs2
      volumeBindingMode: WaitForFirstConsumer
      allowVolumeExpansion: true
      additionalParameters:
        "topolvm.io/device-class": "aix"
```

With a device-class that only the AIX nodes have, Pods with such volumes are scheduled only there.

## How volumes look on the node

- The logical volume is named `tv` and 8 hexadecimal digits. Its label (`lslv`) is the UID of the `LogicalVolume` resource. Do not change the label: TopoLVM finds the volume by it.
- The size is rounded up to whole physical partitions.
- A file system has an inline log and has no stanza in `/etc/filesystems`. While TopoLVM grows a file system there is one, because `chfs` needs it. AIX has no lock for that file, so do not edit it by hand at the same time.
- AIX mounts a device only once. So the file system is mounted at `/var/topolvm/mounts/<UID>`, which only root can enter, and each Pod that uses the volume gets a namefs mount of that. It is unmounted with the last of them. `ro`, `nosuid` and `nodev` in the mount options apply to each Pod by itself; the other options are those of the first Pod.
- A raw block volume is a character device node at the path that the kubelet asks for.

## What does not work

- Snapshots, clones and thin volumes. AIX LVM has no counterpart.
- Other file systems than JFS2.
- Read-only raw block volumes. A read-only device node does not restrict root.
- Shrinking.
