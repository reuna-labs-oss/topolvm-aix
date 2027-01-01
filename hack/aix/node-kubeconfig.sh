#!/usr/bin/env bash
#
# Writes a kubeconfig for the service account of the chart's topolvm-node.
# On AIX the program runs outside a Pod, so it has no projected token; this
# makes a token Secret that does not expire. Run with cluster-admin kubectl.
#
#   hack/aix/node-kubeconfig.sh > kubeconfig
#
# NAMESPACE   namespace of the Helm release (default: topolvm-system)
# SA          service account (default: topolvm-node, <release>-node in general)
# SERVER      URL of the API server as the AIX node reaches it
#             (default: the one in the current kubeconfig)
#
# Delete the Secret <SA>-aix-token to revoke the access of every AIX node.
set -euo pipefail

ns=${NAMESPACE:-topolvm-system}
sa=${SA:-topolvm-node}
secret=$sa-aix-token

kubectl get serviceaccount -n "$ns" "$sa" >/dev/null
kubectl apply -f - >&2 <<YAML
apiVersion: v1
kind: Secret
metadata:
  name: $secret
  namespace: $ns
  annotations:
    kubernetes.io/service-account.name: $sa
type: kubernetes.io/service-account-token
YAML

token=""
for _ in $(seq 30); do
	token=$(kubectl get secret -n "$ns" "$secret" -o jsonpath='{.data.token}' | base64 -d)
	[ -n "$token" ] && break
	sleep 1
done
[ -n "$token" ] || { echo "no token in the Secret $ns/$secret" >&2; exit 1; }
ca=$(kubectl get secret -n "$ns" "$secret" -o jsonpath='{.data.ca\.crt}')
server=${SERVER:-$(kubectl config view --minify -o jsonpath='{.clusters[0].cluster.server}')}

cat <<KUBECONFIG
apiVersion: v1
kind: Config
clusters:
- name: cluster
  cluster:
    server: $server
    certificate-authority-data: $ca
users:
- name: $sa
  user:
    token: $token
contexts:
- name: $sa
  context:
    cluster: cluster
    user: $sa
current-context: $sa
KUBECONFIG
