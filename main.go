package main

import (
	"context"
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
	"worker/pb"
	"worker/routes"
)

func main() {
	workerName := os.Getenv("WORKER_NAME")
	if workerName == "" {
		workerName = "worker-local"
	}

	// Mantiene el registro automatico en Consul si el servicio esta configurado.
	// Consul usa el heartbeat HTTP :8080; el Coordinator utiliza gRPC :50051.
	var cancelConsul context.CancelFunc
	var consulClient *consul.Client
	if consulURL := os.Getenv("CONSUL_HTTP_ADDR"); consulURL != "" {
		workerHost := os.Getenv("WORKER_HOST")
		if workerHost == "" {
			workerHost = workerName
		}
		consulClient = consul.NewClient(consulURL)
		var consulCtx context.Context
		consulCtx, cancelConsul = context.WithCancel(context.Background())
		go consulClient.Maintain(consulCtx, workerName, workerHost)
	}

	predictionController := &controllers.PredictionController{
		WorkerName: workerName,
		ScriptPath: "ml/predict.py",
	}

	// Puerto interno igual en los tres contenedores. Docker asigna nombres distintos.
	listener, err := net.Listen("tcp", ":50051")
	if err != nil {
		log.Fatal("No se pudo abrir el puerto gRPC: ", err)
	}

	grpcServer := grpc.NewServer()
	pb.RegisterPredictionServiceServer(grpcServer, &grpcservice.Server{Controller: predictionController})
	// Permite grpcurl -plaintext localhost:50051 list y describe sin -proto.
	reflection.Register(grpcServer)

	grpcErrors := make(chan error, 1)
	go func() {
		log.Printf("[%s] gRPC escuchando en :50051", workerName)
		grpcErrors <- grpcServer.Serve(listener)
	}()

	// Se conserva el heartbeat HTTP para Consul y para clientes anteriores.
	httpServer := &http.Server{Addr: ":8080", Handler: routes.SetupRoutes(predictionController)}
	httpErrors := make(chan error, 1)
	go func() {
		log.Printf("[%s] HTTP/heartbeat escuchando en :8080", workerName)
		httpErrors <- httpServer.ListenAndServe()
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	select {
	case <-stop:
		log.Printf("[%s] apagado solicitado", workerName)
	case err := <-grpcErrors:
		log.Printf("[%s] error servidor gRPC: %v", workerName, err)
	case err := <-httpErrors:
		log.Printf("[%s] error servidor HTTP: %v", workerName, err)
	}

	if cancelConsul != nil {
		cancelConsul()
	}
	if consulClient != nil {
		deregisterCtx, deregisterCancel := context.WithTimeout(context.Background(), 3*time.Second)
		if err := consulClient.Deregister(deregisterCtx, workerName); err != nil {
			log.Printf("[%s] Error retirando servicio de Consul: %v", workerName, err)
		}
		deregisterCancel()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(ctx); err != nil {
		log.Printf("Error cerrando HTTP: %v", err)
	}
	// Detiene RPCs activas con gracia; se puede agotar docker stop_grace_period.
	grpcServer.GracefulStop()
}
