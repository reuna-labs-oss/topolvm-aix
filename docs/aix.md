# TopoLVM on AIX nodes

`lvmd` and `topolvm-node` can run on an AIX node (ppc64) of a cluster whose control plane is Linux.
The Helm chart installs everything else, but nothing on the AIX node: its images are only for Linux.

This was tested on AIX 7.2 TL4 in a virtual machine that had joined a Kubernetes 1.36 cluster (kind), with the AIX kubelet of [kubernetes-aix](https://github.com/reuna-labs-oss/kubernetes-aix) and the installation below: provisioning, scheduling by capacity, use by Pods, online expansion, deletion, volume statistics, and reboots of the node.
It has not been tested with OpenShift, AIX 7.3 or POWER hardware.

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
$ export CGO_ENABLED=0 GOOS=aix GOARCH=ppc64
$ go build ./cmd/hypertopolvm
```

`hypertopolvm` contains both programs.

The kubelet learns of TopoLVM from the `csi-node-driver-registrar`, which the images of TopoLVM contain for Linux. It builds for AIX without changes. Take the version in `versions.mk`:

```console
$ git clone --depth 1 --branch v2.18.0 https://github.com/kubernetes-csi/node-driver-registrar
$ cd node-driver-registrar && go build -mod=vendor ./cmd/csi-node-driver-registrar
```

## Install

First install the chart of this repository, `charts/topolvm`, with the [values below](#chart-values). The charts that TopoLVM released up to 17.4.0 do not fit: their `LogicalVolume` type lacks the selectable field `spec.nodeName`, and then `topolvm-node` only logs `field label not supported`. The released image 0.43.0 can stay. Then make a kubeconfig for the node from its service account:

```console
$ SERVER=https://api-int.example.com:6443 hack/aix/node-kubeconfig.sh > kubeconfig
```

Write `lvmd.yaml`:

```yaml
device-classes:
  - name: aix
    volume-group: myvg
    spare-gb: 1
    default: true
```

Copy these two files, the two programs and `hack/aix/install-topolvm.sh` to the AIX node. There, as root, after the kubelet has joined the cluster:

```console
# ./install-topolvm.sh -b hypertopolvm -r csi-node-driver-registrar -k kubeconfig -c lvmd.yaml
```

This makes the SRC subsystems `topolvm-node` (with `lvmd` in the same process) and `topolvm-registrar`, which start at boot. Their logs are `/var/log/topolvm-node.log` and `/var/log/topolvm-registrar.log`. `topolvm-node` serves its metrics on port 8080 of the node.

Check that the driver is registered and the capacity is known, which takes up to a minute:

```console
$ kubectl get csinode <name of the node> -o jsonpath='{.spec.drivers[*].name}'
$ kubectl get node <name of the node> -o yaml | grep capacity.topolvm.io
```

A capacity of 0 can mean that the volume group in `lvmd.yaml` does not exist.

The [settings of lvmd](lvmd.md#config-file-format) mean on AIX:

- `stripe` and `stripe-size` become the options `-C` and `-S` of `mklv`. The size of the volume is rounded up to a multiple of the stripes.
- `lvcreate-options`, and `options` of an lvcreate-option-class, are options for `mklv`, such as `["-C", "2", "-S", "64K"]`.
- `physical-volumes` takes names such as `hdisk1`. There are no tags.
- `type: thin` is refused.
- `lvm-command-prefix` has no effect.

`lvmd` can also run by itself. AIX has no `/run`, so set its `socket-name` to, for example, `/var/topolvm/lvmd.sock`, and give `topolvm-node` the same path as `--lvmd-socket` instead of `--embed-lvmd`.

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

Without a volume group on the Linux nodes their Pods fail; choose another `nodeSelector` then.

With a device-class that only the AIX nodes have, Pods with such volumes are scheduled only there.

## How volumes look on the node

- The logical volume is named `tv` and 8 hexadecimal digits. Its label (`lslv`) is the UID of the `LogicalVolume` resource. Do not change the label: TopoLVM finds the volume by it.
- The size is rounded up to whole physical partitions.
- A file system has an inline log and has no stanza in `/etc/filesystems`. While TopoLVM grows a file system there is one, because `chfs` needs it. AIX has no lock for that file, so do not edit it by hand at the same time.
- AIX mounts a device only once. So the file system is mounted at `/var/topolvm/mounts/<UID>`, which only root can enter, and each Pod that uses the volume gets a namefs mount of that. It is unmounted with the last of them. `ro`, `nosuid` and `nodev` in the mount options apply to each Pod by itself; the other options are those of the first Pod.
- A raw block volume is a character device node at the path that the kubelet asks for. But containerd on AIX has no devices for containers, and the admission policy of `aix-machine-config-operator` refuses Pods with `volumeDevices`. So only other runtimes could use it.

## What does not work

- Snapshots, clones and thin volumes. AIX LVM has no counterpart.
- Other file systems than JFS2.
- Read-only raw block volumes. A read-only device node does not restrict root.
- Shrinking.
