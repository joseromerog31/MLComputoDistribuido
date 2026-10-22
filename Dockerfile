FROM golang:1.26-alpine AS builder

WORKDIR /app
RUN apk add --no-cache protobuf
# Versiones fijas de generadores para reproducibilidad.
RUN go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.9 \
 && go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.5.1
ENV PATH="/go/bin:${PATH}"

COPY . .
RUN mkdir -p pb \
 && protoc -I proto --go_out=pb --go_opt=paths=source_relative \
    --go-grpc_out=pb --go-grpc_opt=paths=source_relative proto/prediction.proto
RUN go mod tidy && CGO_ENABLED=0 GOOS=linux go build -o /worker .

FROM python:3.12-slim
WORKDIR /app
COPY ml/requirements.txt ./ml/requirements.txt
RUN pip install --no-cache-dir -r ml/requirements.txt
COPY --from=builder /worker ./worker
COPY ml ./ml
EXPOSE 8080 50051
CMD ["./worker"]
