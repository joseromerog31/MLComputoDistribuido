#!/usr/bin/env sh
set -eu
# Ejecutar desde cualquier directorio con `sh scripts/generate-proto.sh`.
ROOT="$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
cd "$ROOT"
export PATH="$(go env GOPATH)/bin:$PATH"
if ! command -v protoc >/dev/null 2>&1; then
  echo "Falta protoc: sudo apt install -y protobuf-compiler" >&2
  exit 1
fi
if ! command -v protoc-gen-go >/dev/null 2>&1; then
  echo "Falta protoc-gen-go: go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.9" >&2
  exit 1
fi
if ! command -v protoc-gen-go-grpc >/dev/null 2>&1; then
  echo "Falta protoc-gen-go-grpc: go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.5.1" >&2
  exit 1
fi
mkdir -p pb
protoc -I proto --go_out=pb --go_opt=paths=source_relative \
  --go-grpc_out=pb --go-grpc_opt=paths=source_relative proto/prediction.proto
printf 'Generados: pb/prediction.pb.go y pb/prediction_grpc.pb.go\n'
