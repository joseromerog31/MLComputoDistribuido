#!/usr/bin/env bash
set -euo pipefail
# Run at root of actual MLComputoDistribuido checkout after extracting overlay.
for exe in minikube kubectl docker openssl helm; do command -v "$exe" >/dev/null || { echo "Missing $exe" >&2; exit 1; }; done
[[ -f cluster/Dockerfile && -f ml/predict.py && -f data/liga_mx.csv ]] || { echo 'Run from repository root, with cluster/ copied here' >&2; exit 1; }

if ! minikube status >/dev/null 2>&1; then
  minikube start --driver=docker --cpus=4 --memory=8192
fi
kubectl apply -f cluster/k8s/namespace.yaml
bash cluster/scripts/create-secrets.sh

for target in api coordinator worker database; do
  if [[ "$target" == "database" ]];then tag="ml-postgres:local";else tag="ml-$target:local";fi
  echo "Building $target as $tag..."
  docker build --target "$target" -f cluster/Dockerfile -t "$tag" .
  minikube image load "$tag"
done

kubectl apply -f cluster/k8s/postgres.yaml
kubectl apply -f cluster/k8s/kafka.yaml
kubectl -n ml rollout status statefulset/postgres --timeout=240s
kubectl -n ml rollout status statefulset/kafka --timeout=240s
kubectl -n ml wait --for=condition=complete job/kafka-topics --timeout=240s

kubectl apply -f cluster/observability/prometheus.yaml
kubectl apply -f cluster/observability/tempo.yaml
kubectl apply -f cluster/observability/loki.yaml
kubectl apply -f cluster/observability/grafana.yaml
# Loki will not receive Pod logs without its collector.
helm repo add grafana https://grafana.github.io/helm-charts --force-update >/dev/null
helm repo update >/dev/null
helm upgrade --install alloy grafana/alloy -n ml -f cluster/observability/alloy-values.yaml --wait --timeout=240s
kubectl apply -f cluster/k8s/apps.yaml
if [[ "${ROTATE_MTLS:-0}" == "1" ]]; then
  kubectl -n ml rollout restart deployment/ml-coordinator deployment/ml-worker
fi
kubectl -n ml rollout status deployment/ml-api --timeout=240s
kubectl -n ml rollout status deployment/ml-coordinator --timeout=240s
kubectl -n ml rollout status deployment/ml-worker --timeout=240s

cat <<MSG
App pods:
MSG
kubectl -n ml get deployments,pods
printf '\nAPI: kubectl -n ml port-forward svc/ml-api 8080:9000\n'
printf 'Grafana: kubectl -n ml port-forward svc/grafana 3000:3000\n'
printf 'Alloy: installed with Helm (run helm -n ml status alloy to verify)\n'
printf 'Grafana password: kubectl -n ml get secret grafana-admin -o jsonpath="{.data.password}" | base64 -d\n'
