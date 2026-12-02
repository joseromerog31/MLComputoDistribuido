package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"mlcluster/internal/security"
	"mlcluster/internal/telemetry"
	"worker/controllers"
	"worker/grpcservice"
	"worker/pb"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/otel"
	"google.golang.org/grpc"
)

var calls = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "ml_worker_grpc_requests_total", Help: "Worker gRPC requests"}, []string{"method", "status"})
var latency = prometheus.NewHistogram(prometheus.HistogramOpts{Name: "ml_worker_inference_seconds", Help: "Inference duration seconds", Buckets: prometheus.DefBuckets})

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	shutdown, err := telemetry.Init(ctx, "ml-worker")
	if err != nil {
		panic(err)
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = shutdown(c)
	}()
	prometheus.MustRegister(calls, latency)
	creds, err := security.ServerCredentials()
	if err != nil {
		panic(err)
	}
	listener, err := net.Listen("tcp", ":50051")
	if err != nil {
		panic(err)
	}
	name := os.Getenv("HOSTNAME")
	if name == "" {
		name = "ml-worker"
	}
	pred := &controllers.PredictionController{WorkerName: name, ScriptPath: "ml/predict.py"}
	server := grpc.NewServer(grpc.Creds(creds), grpc.UnaryInterceptor(func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		c, span := otel.Tracer("ml-worker").Start(telemetry.GRPCIncoming(ctx), info.FullMethod)
		begin := time.Now()
		res, err := handler(c, req)
		state := "ok"
		if err != nil {
			state = "error"
		}
		calls.WithLabelValues(info.FullMethod, state).Inc()
		latency.Observe(time.Since(begin).Seconds())
		slog.Info("grpc.call", "method", info.FullMethod, "status", state, "trace_id", telemetry.ID(c))
		span.End()
		return res, err
	}))
	pb.RegisterPredictionServiceServer(server, &grpcservice.Server{Controller: pred})
	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.Handler())
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200); _, _ = w.Write([]byte("ok")) })
	metrics := &http.Server{Addr: ":9090", Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := metrics.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("metrics.server.error", "error", err)
		}
	}()
	go func() {
		<-ctx.Done()
		server.GracefulStop()
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = metrics.Shutdown(c)
	}()
	slog.Info("worker.started", "worker", name, "grpc_port", 50051, "mtls", true)
	if err := server.Serve(listener); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
		panic(err)
	}
}
