#!/usr/bin/env bash
set -euo pipefail

# Dev/demo CA. Do not commit keys to git or use in production as a certificate management system.
D="$(mktemp -d)"
trap 'rm -rf "$D"' EXIT

kubectl apply -f cluster/k8s/namespace.yaml

if ! kubectl -n ml get secret ml-database >/dev/null 2>&1; then
  PASS="$(openssl rand -hex 16)"
  kubectl -n ml create secret generic ml-database \
    --from-literal=password="$PASS" \
    --from-literal="url=postgres://postgres:${PASS}@postgres:5432/postgres?sslmode=disable"
fi
if ! kubectl -n ml get secret grafana-admin >/dev/null 2>&1; then
  kubectl -n ml create secret generic grafana-admin --from-literal="password=$(openssl rand -hex 16)"
fi

# Reutilizar la CA de demostración mientras los dos Secrets existan.
# Evita romper conexiones cuando se ejecuta deploy.sh por segunda vez.
if [[ "${ROTATE_MTLS:-0}" != "1" ]] && \
  kubectl -n ml get secret ml-worker-tls >/dev/null 2>&1 && \
  kubectl -n ml get secret ml-coordinator-tls >/dev/null 2>&1; then
  echo 'mTLS secrets already exist: not rotating certificates.'
  exit 0
fi

openssl req -x509 -newkey rsa:2048 -sha256 -days 365 -nodes \
  -subj "/CN=ML Kubernetes Demo CA" \
  -keyout "$D/ca.key" -out "$D/ca.crt" >/dev/null 2>&1

issue_cert() {
  local name="$1" dns="$2" purpose="$3" secret="$4"
  openssl req -new -newkey rsa:2048 -nodes -subj "/CN=${name}" \
    -keyout "$D/$name.key" -out "$D/$name.csr" >/dev/null 2>&1
  cat >"$D/$name.ext" <<CONF
basicConstraints=critical,CA:FALSE
keyUsage=critical,digitalSignature,keyEncipherment
extendedKeyUsage=${purpose}
subjectAltName=DNS:${dns}
CONF
  openssl x509 -req -in "$D/$name.csr" -CA "$D/ca.crt" -CAkey "$D/ca.key" \
    -CAcreateserial -out "$D/$name.crt" -days 30 -sha256 -extfile "$D/$name.ext" >/dev/null 2>&1
  kubectl -n ml create secret generic "$secret" \
    --from-file=tls.crt="$D/$name.crt" \
    --from-file=tls.key="$D/$name.key" \
    --from-file=ca.crt="$D/ca.crt" \
    --dry-run=client -o yaml | kubectl apply -f -
}
issue_cert "ml-worker" "ml-worker-headless.ml.svc.cluster.local" "serverAuth" "ml-worker-tls"
issue_cert "ml-coordinator" "ml-coordinator.ml.svc.cluster.local" "clientAuth" "ml-coordinator-tls"
# CA key deliberately not retained; re-running rotates both certificate Secrets.
echo "mTLS demo secrets applied. If deployments already exist, restart BOTH coordinator and worker deployments together."
