#!/usr/bin/sh
#
# Installs the node part of TopoLVM on AIX as two SRC subsystems in the group
# "topolvm", and starts them at boot from /etc/inittab:
#
#   topolvm-node       topolvm-node with lvmd in the same process
#   topolvm-registrar  csi-node-driver-registrar, which announces it to the kubelet
#
# Run as root on the AIX node, after the kubelet has joined the cluster.
#
#   install-topolvm.sh [-b hypertopolvm] [-r csi-node-driver-registrar]
#                      [-k kubeconfig] [-c lvmd.yaml] [-n NODE_NAME]
#   install-topolvm.sh -u
#
#   -b, -r, -k, -c  files to install (default: keep the installed ones)
#   -n  name of the Node object (default: the host name in lower case)
#   -u  uninstall: stop and remove the subsystems (files and volumes stay)
set -eu

BIN_DIR=/opt/topolvm/bin
CONF_DIR=/etc/topolvm
KUBELET_DIR=/var/lib/kubelet
SOCKET_DIR=$KUBELET_DIR/plugins/topolvm.io/node
SOCKET=$SOCKET_DIR/csi-topolvm.sock
GROUP=topolvm
STOP_TIMEOUT=30

binary="" registrar="" kubeconfig="" config="" uninstall=0
node=$(hostname | tr 'A-Z' 'a-z')
while getopts "b:r:k:c:n:u" opt; do
	case $opt in
	b) binary=$OPTARG ;;
	r) registrar=$OPTARG ;;
	k) kubeconfig=$OPTARG ;;
	c) config=$OPTARG ;;
	n) node=$OPTARG ;;
	u) uninstall=1 ;;
	*) sed -n '3,18p' "$0"; exit 2 ;;
	esac
done

if [ "$(uname -s)" != "AIX" ]; then
	echo "this script must run on the AIX node" >&2
	exit 1
fi

# Stop and delete a subsystem. rmssys accepts one that is still stopping, but
# then SRC does not start its successor, so wait.
remove_subsystem() {
	lssrc -s $1 >/dev/null 2>&1 || return 0
	stopsrc -s $1 >/dev/null 2>&1 || true
	i=0
	until lssrc -s $1 | grep inoperative >/dev/null; do
		[ $i -eq $STOP_TIMEOUT ] && stopsrc -f -s $1 >/dev/null 2>&1
		[ $i -lt $((STOP_TIMEOUT + 30)) ] || { echo "$1 does not stop" >&2; exit 1; }
		sleep 1
		i=$((i + 1))
	done
	rmssys -s $1
}

# install_file SOURCE TARGET MODE: replace a file that may be in use.
install_file() {
	if [ -n "$1" ]; then
		cp "$1" "$2.new"
		chmod $3 "$2.new"
		mv "$2.new" "$2"
	fi
	[ -f "$2" ] || { echo "$2 is missing" >&2; exit 2; }
}

# add_subsystem NAME INITTAB_ID ARGUMENTS. An inittab identifier has at most 14
# characters.
add_subsystem() {
	log=/var/log/$1.log
	mkssys -s $1 -G $GROUP -p $BIN_DIR/keep-running -a "$log $3" -u 0 -S -n 15 -f 9 -w $STOP_TIMEOUT -R -Q \
		-i /dev/null -o /dev/null -e /dev/null
	entry="$2:2:once:/usr/bin/startsrc -s $1 >/dev/console 2>&1"
	if lsitab $2 >/dev/null 2>&1; then
		chitab "$entry"
	else
		mkitab -i $after "$entry"
	fi
	after=$2
	startsrc -s $1
	sleep 3
	lssrc -s $1
	lssrc -s $1 | grep active >/dev/null || { echo "$1 did not stay up; see $log" >&2; exit 1; }
}

remove_subsystem topolvm-registrar
remove_subsystem topolvm-node
if [ $uninstall -eq 1 ]; then
	rmitab tlvmregistrar >/dev/null 2>&1 || true
	rmitab topolvm >/dev/null 2>&1 || true
	echo "removed the subsystems topolvm-node and topolvm-registrar"
	exit 0
fi

mkdir -p $BIN_DIR $CONF_DIR $SOCKET_DIR
chmod 0700 $CONF_DIR
install_file "$binary" $BIN_DIR/hypertopolvm 0755
install_file "$registrar" $BIN_DIR/csi-node-driver-registrar 0755
install_file "$kubeconfig" $CONF_DIR/kubeconfig 0600
install_file "$config" $CONF_DIR/lvmd.yaml 0600

# Both programs end when they cannot reach the API server or each other, and SRC
# gives up after a few failures in a row. So run them in a loop.
cat >$BIN_DIR/keep-running <<'SCRIPT'
#!/usr/bin/sh
# keep-running LOG PROGRAM [ARGUMENT...]
# SRC would empty the log at each start, and stdout and stderr would overwrite
# each other in it; so open it here and keep the one before.
log=$1
shift
[ ! -f $log ] || mv $log $log.old
exec >>$log 2>&1
trap 'trap "" TERM; kill $pid 2>/dev/null; wait $pid; exit 0' TERM
while :; do
	"$@" &
	pid=$!
	wait $pid
	rc=$?
	echo "$(date): $* ended with exit code $rc; starting it again in 10 seconds"
	sleep 10 &
	pid=$!
	wait $pid
done
SCRIPT
chmod 0755 $BIN_DIR/keep-running

after=rctcpip
lsitab kubelet >/dev/null 2>&1 && after=kubelet
add_subsystem topolvm-node topolvm "/usr/bin/env KUBECONFIG=$CONF_DIR/kubeconfig $BIN_DIR/hypertopolvm topolvm-node --nodename=$node --embed-lvmd --config=$CONF_DIR/lvmd.yaml --csi-socket=$SOCKET --enable-volume-health=false"
add_subsystem topolvm-registrar tlvmregistrar "$BIN_DIR/csi-node-driver-registrar --csi-address=$SOCKET --kubelet-registration-path=$SOCKET --plugin-registration-path=$KUBELET_DIR/plugins_registry"
echo "installed; logs: /var/log/topolvm-node.log /var/log/topolvm-registrar.log"
