#!/usr/bin/env bash
set -Eeuo pipefail

# Uso: bash scripts/test-fault-tolerance.sh [URL_API] [LIMITE]
# Ejecutar con la API accesible por port-forward y Minikube iniciado.
API="${1:-http://localhost:8080}"
LIMIT="${2:-9}"
NAMESPACE="ml"
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SMOKE="$ROOT/scripts/smoke-test.sh"
DNS_SETTLE_SECONDS="${DNS_SETTLE_SECONDS:-35}"

if [[ ! -f "$SMOKE" ]]; then
  echo "ERROR: no se encontró $SMOKE" >&2
  exit 2
fi
if ! command -v kubectl >/dev/null 2>&1; then
  echo 'ERROR: falta kubectl' >&2
  exit 2
fi
if ! kubectl -n "$NAMESPACE" get deployment ml-worker >/dev/null 2>&1; then
  echo 'ERROR: ml-worker no está desplegado en el namespace ml.' >&2
  exit 2
fi

ORIGINAL=$(kubectl -n "$NAMESPACE" get deployment ml-worker -o jsonpath='{.spec.replicas}')
ORIGINAL="${ORIGINAL:-1}"
RESTORED=false
cleanup() {
  local result=$?
  trap - EXIT INT TERM
  if [[ "$RESTORED" != true ]]; then
    printf '\nRestaurando la configuración original: %s réplicas...\n' "$ORIGINAL"
    kubectl -n "$NAMESPACE" scale deployment/ml-worker --replicas="$ORIGINAL" || true
    kubectl -n "$NAMESPACE" rollout status deployment/ml-worker --timeout=240s || true
  fi
  exit "$result"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

run_case() {
  local replicas="$1"
  printf '\n========== PRUEBA CON %s WORKER(S) ==========\n' "$replicas"
  local current
  current=$(kubectl -n "$NAMESPACE" get deployment ml-worker -o jsonpath='{.spec.replicas}')
  kubectl -n "$NAMESPACE" scale deployment/ml-worker --replicas="$replicas"
  kubectl -n "$NAMESPACE" rollout status deployment/ml-worker --timeout=240s
  kubectl -n "$NAMESPACE" get pods -l app=ml-worker -o wide
  if [[ "$current" != "$replicas" ]]; then
    printf 'Esperando actualización de DNS del Service headless (%ss)...\n' "$DNS_SETTLE_SECONDS"
    sleep "$DNS_SETTLE_SECONDS"
  fi
  bash "$SMOKE" "$API" "$replicas" "$LIMIT"
}

run_case 3
run_case 2
run_case 1
run_case 3

printf '\n========== PRUEBA DE RECUPERACIÓN DE UN POD ==========\n'
POD=$(kubectl -n "$NAMESPACE" get pods -l app=ml-worker -o jsonpath='{.items[0].metadata.name}')
if [[ -z "$POD" ]]; then
  echo 'ERROR: no se encontró ningún worker para eliminar.' >&2
  exit 1
fi
printf 'Eliminando %s; el Deployment debe crear un reemplazo...\n' "$POD"
kubectl -n "$NAMESPACE" delete pod "$POD" --wait=true
kubectl -n "$NAMESPACE" rollout status deployment/ml-worker --timeout=240s
kubectl -n "$NAMESPACE" get pods -l app=ml-worker -o wide

STILL_PRESENT=$(kubectl -n "$NAMESPACE" get pods -l app=ml-worker -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}' | grep -Fxc "$POD" || true)
if [[ "$STILL_PRESENT" != 0 ]]; then
  echo 'ERROR: el pod eliminado sigue presente; revisar la recuperación.' >&2
  exit 1
fi

printf 'Esperando actualización de DNS (%ss)...\n' "$DNS_SETTLE_SECONDS"
sleep "$DNS_SETTLE_SECONDS"
bash "$SMOKE" "$API" 3 "$LIMIT"

printf '\nSUCCESS: capacidad reducida (3,2,1) y recuperación de Pod verificadas.\n'
# Al salir, el trap devuelve las réplicas al valor original.
