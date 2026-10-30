package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/reflection"

	"worker/consul"
	"worker/controllers"
	"worker/grpcservice"
	"worker/kafkamq"
	"worker/pb"
	"worker/routes"
)

func envOrDefault(key, fallback string) string {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	return value
}

func main() {
	workerName := envOrDefault("WORKER_NAME", "worker-local")
	workerHost := envOrDefault("WORKER_HOST", workerName)
	consulAddress := envOrDefault("CONSUL_HTTP_ADDR", "http://localhost:8500")

	predictionController := &controllers.PredictionController{
		WorkerName: workerName,
		ScriptPath: "ml/predict.py",
	}

	// Reservar ambos puertos antes de anunciar la instancia en Consul.
	httpServer := &http.Server{Addr: ":8080", Handler: routes.SetupRoutes(predictionController)}
	httpListener, err := net.Listen("tcp", httpServer.Addr)
	if err != nil {
		log.Fatalf("[%s] no se pudo abrir HTTP: %v", workerName, err)
	}
	grpcListener, err := net.Listen("tcp", ":50051")
	if err != nil {
		_ = httpListener.Close()
		log.Fatalf("[%s] no se pudo abrir gRPC: %v", workerName, err)
	}

	grpcServer := grpc.NewServer()
	pb.RegisterPredictionServiceServer(grpcServer, &grpcservice.Server{Controller: predictionController})
	// Permite grpcurl list/describe sin .proto, solo en red de desarrollo.
	reflection.Register(grpcServer)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	serverErrors := make(chan error, 2)
	go func() {
		if err := httpServer.Serve(httpListener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErrors <- err
		}
	}()
	go func() {
		if err := grpcServer.Serve(grpcListener); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			serverErrors <- err
		}
	}()
	log.Printf("[WORKER] %s escuchando HTTP :8080 y gRPC :50051", workerName)

	if kafkaBrokers := os.Getenv("KAFKA_BROKERS"); kafkaBrokers != "" {
		consumer := kafkamq.NewConsumer(kafkaBrokers, workerName, predictionController)
		go consumer.Run(ctx)
	}

	consulClient := consul.NewClient(consulAddress)
	maintenanceDone := make(chan struct{})
	go func() {
		defer close(maintenanceDone)
		consulClient.Maintain(ctx, workerName, workerHost)
	}()

	select {
	case <-ctx.Done():
		log.Printf("[WORKER] apagando %s", workerName)
	case err := <-serverErrors:
		log.Printf("[WORKER] error de servidor %s: %v", workerName, err)
	}
	stop()
	<-maintenanceDone

	deregCtx, cancelDereg := context.WithTimeout(context.Background(), 4*time.Second)
	if err := consulClient.Deregister(deregCtx, workerName); err != nil {
		log.Printf("[CONSUL] no se pudo desregistrar %s: %v", workerName, err)
	}
	cancelDereg()

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancelShutdown()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Printf("[HTTP] error de apagado: %v", err)
		_ = httpServer.Close()
	}
	grpcDone := make(chan struct{})
	go func() {
		grpcServer.GracefulStop()
		close(grpcDone)
	}()
	select {
	case <-grpcDone:
	case <-shutdownCtx.Done():
		log.Printf("[GRPC] agotado tiempo de apagado; forzando Stop")
		grpcServer.Stop()
		<-grpcDone
	}
}
