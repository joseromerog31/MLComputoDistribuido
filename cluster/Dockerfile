# Build context: raíz del repositorio original; docker build -f cluster/Dockerfile .
FROM golang:1.26-alpine AS builder
WORKDIR /src
COPY . .
WORKDIR /src/cluster
RUN go mod tidy && CGO_ENABLED=0 go build -o /bin/ml-api ./cmd/api \
 && CGO_ENABLED=0 go build -o /bin/ml-coordinator ./cmd/coordinator \
 && CGO_ENABLED=0 go build -o /bin/ml-worker ./cmd/worker

FROM debian:bookworm-slim AS base
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates \
 && rm -rf /var/lib/apt/lists/*
WORKDIR /app

FROM base AS api
COPY --from=builder /bin/ml-api /app/ml-api
EXPOSE 9000
ENTRYPOINT ["/app/ml-api"]

FROM base AS coordinator
COPY --from=builder /bin/ml-coordinator /app/ml-coordinator
EXPOSE 9090
ENTRYPOINT ["/app/ml-coordinator"]

FROM python:3.12-slim AS worker
WORKDIR /app
COPY ml/requirements.txt /app/requirements.txt
RUN pip install --no-cache-dir -r /app/requirements.txt
COPY ml /app/ml
COPY --from=builder /bin/ml-worker /app/ml-worker
EXPOSE 50051 9090
ENTRYPOINT ["/app/ml-worker"]

FROM postgres:16 AS database
COPY database/01-init.sql /docker-entrypoint-initdb.d/01-init.sql
COPY database/02-import.sql /docker-entrypoint-initdb.d/02-import.sql
COPY database/03-features.sql /docker-entrypoint-initdb.d/03-features.sql
COPY cluster/db/04-jobs.sql /docker-entrypoint-initdb.d/04-jobs.sql
COPY data/liga_mx.csv /data/liga_mx.csv
