FROM golang:1.26-alpine AS builder

WORKDIR /app
RUN apk add --no-cache protobuf
RUN go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.9 \
 && go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.5.1
ENV PATH="/go/bin:${PATH}"

# Este Dockerfile se construye con context: . para compartir worker/pb con el Coordinator.
COPY . .
RUN mkdir -p pb \
 && protoc -I proto --go_out=pb --go_opt=paths=source_relative \
    --go-grpc_out=pb --go-grpc_opt=paths=source_relative proto/prediction.proto
WORKDIR /app/coordinator
RUN go mod tidy && CGO_ENABLED=0 GOOS=linux go build -o /coordinator .

FROM alpine:3.21
WORKDIR /app
COPY --from=builder /coordinator ./coordinator
EXPOSE 9000
CMD ["./coordinator"]