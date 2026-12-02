#!/usr/bin/env bash
# Pruebas de RPC y autenticacion mTLS para MLComputoDistribuido.
# Ejecutar desde cualquier directorio: bash scripts/test-mtls-grpc.sh
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
NAMESPACE="${NAMESPACE:-ml}"
LOCAL_PORT="${LOCAL_PORT:-50051}"
SERVER_ID="ml-worker-headless.ml.svc.cluster.local"
METHOD_PREFIX="prediction.v1.PredictionService"

for tool in kubectl grpcurl base64 openssl python3 grep sed seq; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "ERROR: falta la herramienta $tool" >&2
    exit 1
  fi
done

if [[ ! -f "$ROOT/proto/prediction.proto" ]]; then
  echo "ERROR: no encuentro $ROOT/proto/prediction.proto" >&2
  exit 1
fi

umask 077
TMP_DIR="$(mktemp -d)"
PF_PID=""
cleanup() {
  if [[ -n "$PF_PID" ]]; then
    kill "$PF_PID" 2>/dev/null || true
    wait "$PF_PID" 2>/dev/null || true
  fi
  rm -rf "$TMP_DIR"
}
trap cleanup EXIT

extract_secret_field() {
  local secret="$1" key="$2" dest="$3"
  kubectl -n "$NAMESPACE" get secret "$secret" \
    -o "go-template={{index .data \"$key\"}}" \
    | base64 --decode > "$dest"
  if [[ ! -s "$dest" ]]; then
    echo "ERROR: el campo $key del Secret $secret no tiene contenido" >&2
    exit 1
  fi
}

reject_expected() {
  local title="$1"; shift
  local output
  if output="$("$@" 2>&1)"; then
    echo "ERROR: $title fue aceptado inesperadamente" >&2
    echo "$output" >&2
    return 1
  fi
  echo "[OK] $title: rechazado como se esperaba"
  printf '%s\n' "$output" | sed -n '1,2p'
}

echo "1. Verificando Worker y Secrets..."
kubectl -n "$NAMESPACE" rollout status deployment/ml-worker --timeout=120s
POD="$(kubectl -n "$NAMESPACE" get pods -l app=ml-worker \
  -o jsonpath='{.items[0].metadata.name}')"
if [[ -z "$POD" ]]; then
  echo "ERROR: no encontre Pods ml-worker" >&2
  exit 1
fi
echo "Worker elegido: $POD"
extract_secret_field ml-worker-tls ca.crt "$TMP_DIR/ca.crt"
extract_secret_field ml-coordinator-tls tls.crt "$TMP_DIR/client.crt"
extract_secret_field ml-coordinator-tls tls.key "$TMP_DIR/client.key"

# Verifica que el certificado del Coordinator todavia sea valido.
openssl x509 -in "$TMP_DIR/client.crt" -checkend 0 -noout >/dev/null

echo "2. Creando tunel local hacia el gRPC del Worker..."
kubectl -n "$NAMESPACE" port-forward --address 127.0.0.1 \
  "pod/$POD" "$LOCAL_PORT:50051" \
  > "$TMP_DIR/port-forward.log" 2>&1 &
PF_PID="$!"
READY=0
for _ in $(seq 1 40); do
  if grep -q "Forwarding from 127.0.0.1:$LOCAL_PORT" "$TMP_DIR/port-forward.log"; then
    READY=1
    break
  fi
  if ! kill -0 "$PF_PID" 2>/dev/null; then
    break
  fi
  sleep 0.25
done
if [[ "$READY" != "1" ]]; then
  echo "ERROR: no se pudo crear el tunel gRPC:" >&2
  cat "$TMP_DIR/port-forward.log" >&2
  exit 1
fi

TARGET="127.0.0.1:$LOCAL_PORT"
BASE=(-max-time 25 -import-path "$ROOT/proto" -proto prediction.proto)
MTLS=(-authority "$SERVER_ID" -cacert "$TMP_DIR/ca.crt" \
  -cert "$TMP_DIR/client.crt" -key "$TMP_DIR/client.key")

echo "3. Test positivo: gRPC Health con certificado autorizado..."
HEALTH="$(grpcurl "${BASE[@]}" "${MTLS[@]}" -d '{}' \
  "$TARGET" "$METHOD_PREFIX/Health")"
printf '%s\n' "$HEALTH"
python3 -c 'import json,sys; x=json.load(sys.stdin); assert x.get("status")=="ok" and x.get("worker"), "Health no devolvio ok y worker"' <<< "$HEALTH"
echo "[OK] Health mTLS"

echo "4. Test positivo: gRPC PredictBatch + Python con mTLS..."
RESULT="$(grpcurl "${BASE[@]}" "${MTLS[@]}" \
  -d '{"records":[{"id":"1","homeAvgGoalsLast5":1.5},{"id":"2","homeAvgGoalsLast5":0.7}]}' \
  "$TARGET" "$METHOD_PREFIX/PredictBatch")"
printf '%s\n' "$RESULT"
python3 -c 'import json,sys; x=json.load(sys.stdin); assert int(x.get("processed",0))==2 and len(x.get("predictions",[]))==2 and x.get("worker"), "Predicciones incompletas"' <<< "$RESULT"
echo "[OK] PredictBatch mTLS"

echo "5. Tests negativos: conexiones que DEBEN ser rechazadas..."
reject_expected "Cliente sin certificado" \
  grpcurl "${BASE[@]}" -authority "$SERVER_ID" -cacert "$TMP_DIR/ca.crt" \
  -d '{}' "$TARGET" "$METHOD_PREFIX/Health"

reject_expected "Comunicacion gRPC sin TLS (-plaintext)" \
  grpcurl -max-time 8 -plaintext -import-path "$ROOT/proto" -proto prediction.proto \
  -d '{}' "$TARGET" "$METHOD_PREFIX/Health"

reject_expected "Identidad de servidor incorrecta" \
  grpcurl "${BASE[@]}" -authority "otro-worker.ml.svc.cluster.local" \
  -cacert "$TMP_DIR/ca.crt" -cert "$TMP_DIR/client.crt" \
  -key "$TMP_DIR/client.key" -d '{}' "$TARGET" "$METHOD_PREFIX/Health"

openssl req -x509 -newkey rsa:2048 -sha256 -nodes -days 1 \
  -subj "/CN=cliente-no-confiable" \
  -addext "extendedKeyUsage=clientAuth" \
  -addext "subjectAltName=DNS:ml-coordinator.ml.svc.cluster.local" \
  -keyout "$TMP_DIR/untrusted.key" -out "$TMP_DIR/untrusted.crt" \
  >/dev/null 2>&1
reject_expected "Cliente con certificado no firmado por nuestra CA" \
  grpcurl "${BASE[@]}" -authority "$SERVER_ID" \
  -cacert "$TMP_DIR/ca.crt" -cert "$TMP_DIR/untrusted.crt" \
  -key "$TMP_DIR/untrusted.key" -d '{}' \
  "$TARGET" "$METHOD_PREFIX/Health"

echo
echo "SUCCESS: gRPC Health, PredictBatch y cuatro rechazos de seguridad verificados."
echo "Los archivos temporales de certificados se eliminaran al salir."
