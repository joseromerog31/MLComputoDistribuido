#!/usr/bin/env bash
set -euo pipefail

# Uso: bash scripts/smoke-test.sh [URL_API] [WORKERS_ESPERADOS] [LIMITE]
# Ejemplo: bash scripts/smoke-test.sh http://localhost:8080 2 9chmod +x scripts/smoke-test.sh scripts/test-fault-tolerance.sh
API="${1:-http://localhost:8080}"
EXPECTED_WORKERS="${2:-3}"
LIMIT="${3:-9}"

if ! [[ "$EXPECTED_WORKERS" =~ ^[1-9][0-9]*$ ]] ||
   ! [[ "$LIMIT" =~ ^[1-9][0-9]*$ ]] ||
   (( EXPECTED_WORKERS > LIMIT || LIMIT > 5000 )); then
  echo 'ERROR: WORKERS_ESPERADOS y LIMITE deben ser enteros positivos; WORKERS_ESPERADOS <= LIMITE <= 5000.' >&2
  exit 2
fi

for program in curl python3; do
  if ! command -v "$program" >/dev/null 2>&1; then
    echo "ERROR: falta $program" >&2
    exit 2
  fi
done

printf '1. Comprobando API en %s...\n' "$API"
curl -fsS --connect-timeout 5 --max-time 15 "$API/health"
echo

printf '2. Creando trabajo: limit=%s; workers esperados=%s...\n' "$LIMIT" "$EXPECTED_WORKERS"
RESPONSE=$(curl -fsS --connect-timeout 5 --max-time 30 \
  -X POST "$API/predict-batch-async" \
  -H 'Content-Type: application/json' \
  -d "{\"limit\":$LIMIT}")
JOB_ID=$(printf '%s' "$RESPONSE" | python3 -c '
import json, sys
reply = json.load(sys.stdin)
job_id = reply.get("job_id", "")
if not isinstance(job_id, str) or not job_id.startswith("job-"):
    sys.exit("ERROR: respuesta sin job_id válido: " + repr(reply))
print(job_id)
')
printf 'Job creado: %s\n' "$JOB_ID"

echo '3. Consultando resultado del trabajo...'
for i in $(seq 1 90); do
  RESULT=$(curl -fsS --connect-timeout 5 --max-time 20 "$API/jobs/$JOB_ID")
  STATUS=$(printf '%s' "$RESULT" | python3 -c 'import json,sys; print(json.load(sys.stdin).get("status", ""))')
  printf 'Intento %d: %s\n' "$i" "$STATUS"

  case "$STATUS" in
    completed)
      printf '%s' "$RESULT" | python3 -c '
import json, sys
job = json.load(sys.stdin)
expected = int(sys.argv[1]); limit = int(sys.argv[2])
predictions = job.get("predictions") or []
distribution = job.get("distribution") or []
counts = [int(w.get("processed", -1)) for w in distribution]
workers = [w.get("worker") for w in distribution]
checks = {
    "estado completed": job.get("status") == "completed",
    "total_records": job.get("total_records") == limit,
    "predicciones completas": len(predictions) == limit,
    "workers_used": job.get("workers_used") == expected,
    "tasks_total": job.get("tasks_total") == expected,
    "tasks_completed": job.get("tasks_completed") == expected,
    "entradas en distribution": len(distribution) == expected,
    "suma de registros por worker": sum(counts) == limit,
    "workers distintos": len(set(workers)) == expected and all(workers),
    "todos los workers procesaron registros": all(c > 0 for c in counts),
    "distribucion equilibrada": bool(counts) and max(counts) - min(counts) <= 1,
    "ids de prediccion unicos": len({p.get("id") for p in predictions}) == limit,
}
print("\nResumen de resultados:")
print(json.dumps({
    "job_id": job.get("job_id"),
    "status": job.get("status"),
    "total_records": job.get("total_records"),
    "tasks_total": job.get("tasks_total"),
    "tasks_completed": job.get("tasks_completed"),
    "workers_used": job.get("workers_used"),
    "distribution": distribution,
    "prediction_count": len(predictions),
}, indent=2, ensure_ascii=False))
for check, passed in checks.items():
    print(("OK" if passed else "ERROR") + ": " + check)
if not all(checks.values()):
    sys.exit("FAIL: la distribución o los resultados no cumplen lo esperado")
print("SUCCESS: Kafka -> Coordinator -> gRPC -> Python -> PostgreSQL")
' "$EXPECTED_WORKERS" "$LIMIT"
      exit $?
      ;;
    failed)
      printf '%s\n' "$RESULT" | python3 -m json.tool
      echo 'FAIL: el trabajo terminó en estado failed' >&2
      exit 1
      ;;
    queued|processing)
      ;;
    *)
      printf 'ERROR: estado desconocido: %s\n' "$STATUS" >&2
      exit 1
      ;;
  esac

  sleep 2
done

echo 'FAIL: tiempo de espera agotado (180 segundos aproximadamente)' >&2
exit 1