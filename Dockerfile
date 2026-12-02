
# =====================================
# 1. Compilacion de los microservicios
# =====================================
FROM golang:1.26-alpine AS builder

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

ENV CGO_ENABLED=0

RUN go build -trimpath -o /out/ml-api ./cmd/api \
 && go build -trimpath -o /out/ml-coordinator ./cmd/coordinator \
 && go build -trimpath -o /out/ml-worker ./cmd/worker


# =====================================
# 2. API
# =====================================
FROM alpine:3.22 AS api

RUN apk add --no-cache ca-certificates
WORKDIR /app

COPY --from=builder /out/ml-api ./ml-api
COPY frontend ./frontend

USER 10001:10001

EXPOSE 9000
ENTRYPOINT ["./ml-api"]


# =====================================
# 3. Coordinator
# =====================================
FROM alpine:3.22 AS coordinator

RUN apk add --no-cache ca-certificates
WORKDIR /app

COPY --from=builder /out/ml-coordinator ./ml-coordinator

USER 10001:10001

EXPOSE 9090
ENTRYPOINT ["./ml-coordinator"]


# =====================================
# 4. Worker: Go + Python
# =====================================
FROM python:3.12-slim AS worker

WORKDIR /app

COPY ml/requirements.txt ./ml/requirements.txt

RUN pip install --no-cache-dir -r ml/requirements.txt

COPY --from=builder /out/ml-worker ./ml-worker
COPY ml ./ml

EXPOSE 50051 9090
ENTRYPOINT ["./ml-worker"]


# =====================================
# 5. PostgreSQL
# =====================================
FROM postgres:16 AS database

COPY database/01-init.sql \
  /docker-entrypoint-initdb.d/01-init.sql

COPY database/02-import.sql \
  /docker-entrypoint-initdb.d/02-import.sql

COPY database/03-features.sql \
  /docker-entrypoint-initdb.d/03-features.sql

COPY data/liga_mx.csv /data/liga_mx.csv
