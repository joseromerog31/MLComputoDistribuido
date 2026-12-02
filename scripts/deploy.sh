#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

# Verificar herramientas
for tool in minikube kubectl docker openssl helm; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "Falta instalar: $tool"
    exit 1
  fi
done

# Verificar archivos esenciales
for file in Dockerfile go.mod ml/predict.py data/liga_mx.csv; do
  if [[ ! -f "$file" ]]; then
    echo "Archivo faltante: $file"
    exit 1
  fi
done

# Iniciar Minikube si no esta funcionando
if ! minikube status >/dev/null 2>&1; then
  minikube start --driver=docker --cpus=4 --memory=8192
fi

# Namespace y secretos
kubectl apply -f k8s/namespace.yaml
bash scripts/create-secrets.sh

# Construccion de las cuatro imagenes
for target in api coordinator worker database; do
  if [[ "$target" == "database" ]]; then
    image="ml-postgres:local"
  else
    image="ml-${target}:local"
  fi

  echo "Construyendo $image"

  docker build \
    --target "$target" \
    -f Dockerfile \
    -t "$image" .

  minikube image load --overwrite "$image"
done

# Infraestructura
kubectl apply -f k8s/postgres.yaml
kubectl apply -f k8s/kafka.yaml

kubectl -n ml rollout status \
  statefulset/postgres --timeout=240s

# Esperar primero al Controller KRaft
kubectl -n ml rollout status \
  statefulset/kafka-controller \
  --timeout=240s

# Después esperar al Broker
kubectl -n ml rollout status \
  statefulset/kafka-broker \
  --timeout=240s

kubectl -n ml wait \
  --for=condition=complete \
  job/kafka-topics \
  --timeout=240s

# Observabilidad
kubectl apply -f observability/prometheus.yaml
kubectl apply -f observability/tempo.yaml
kubectl apply -f observability/loki.yaml
kubectl apply -f observability/grafana.yaml

helm repo add grafana \
  https://grafana.github.io/helm-charts \
  --force-update

helm repo update

helm upgrade --install alloy grafana/alloy \
  -n ml \
  -f observability/alloy-values.yaml \
  --wait \
  --timeout=240s

# Microservicios
kubectl apply -f k8s/apps.yaml

# Reiniciar para utilizar imagenes actualizadas
kubectl -n ml rollout restart \
  deployment/ml-api \
  deployment/ml-coordinator \
  deployment/ml-worker

# Esperar a que las replicas esten listas
for service in ml-api ml-coordinator ml-worker; do
  kubectl -n ml rollout status \
    "deployment/$service" \
    --timeout=240s
done

echo "Despliegue terminado"
kubectl -n ml get deployments
kubectl -n ml get pods -o wide

echo "API:"
echo "kubectl -n ml port-forward svc/ml-api 8080:9000"

echo "Grafana:"
echo "kubectl -n ml port-forward svc/grafana 3000:3000"