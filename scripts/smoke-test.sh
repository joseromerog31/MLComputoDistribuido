
#!/usr/bin/env bash
set -euo pipefail

API="${1:-http://localhost:8080}"

echo "1. Comprobando API..."
curl -fsS "$API/health"
echo

echo "2. Publicando trabajo en Kafka..."

RESPONSE=$(curl -fsS \
  -X POST "$API/predict-batch-async" \
  -H "Content-Type: application/json" \
  -d '{"limit":9}')

JOB_ID=$(printf '%s' "$RESPONSE" | \
  python3 -c 'import json,sys; print(json.load(sys.stdin)["job_id"])')

echo "Job creado: $JOB_ID"

echo "3. Consultando estado en PostgreSQL..."

for i in $(seq 1 90); do
  RESULT=$(curl -fsS "$API/jobs/$JOB_ID")

  STATUS=$(printf '%s' "$RESULT" | \
    python3 -c 'import json,sys; print(json.load(sys.stdin)["status"])')

  echo "Intento $i: $STATUS"

  if [[ "$STATUS" == "completed" ]]; then
    printf '%s' "$RESULT" | python3 -c '
import json
import sys

job = json.load(sys.stdin)

predictions = job.get("predictions") or []
distribution = job.get("distribution") or []

print(json.dumps(job, indent=2, ensure_ascii=False))

valid = (
    job.get("total_records") == 9
    and len(predictions) == 9
    and job.get("workers_used") == 3
    and job.get("tasks_completed") == 3
    and sum(w["processed"] for w in distribution) == 9
)

if not valid:
    print("ERROR: distribución o resultados incorrectos")
    sys.exit(1)

print("SUCCESS: Kafka -> Coordinator -> gRPC -> Python -> PostgreSQL")
'
    exit $?
  fi

  if [[ "$STATUS" == "failed" ]]; then
    echo "$RESULT"
    echo "ERROR: el trabajo fallo"
    exit 1
  fi

  sleep 2
done

echo "ERROR: tiempo de espera agotado"
exit 1