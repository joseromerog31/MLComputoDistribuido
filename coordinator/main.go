package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"coordinator/controllers"
	"coordinator/discovery"
	"coordinator/kafkamq"
	"coordinator/models"
	"coordinator/routes"
)

func main() {
	db, err := connectDatabase()
	if err != nil {
		log.Fatal("Error conectando PostgreSQL: ", err)
	}
	defer db.Close()
	log.Println("Coordinator conectado a PostgreSQL")

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	consulAddress := os.Getenv("CONSUL_HTTP_ADDR")
	if consulAddress == "" {
		consulAddress = "http://localhost:8500"
	}
	batchController := &controllers.BatchController{
		PartidoModel: &models.PartidoModel{DB: db},
		Discovery:    discovery.NewClient(consulAddress),
	}
	if brokers := os.Getenv("KAFKA_BROKERS"); brokers != "" {
		manager := kafkamq.NewManager(brokers)
		defer manager.Close()
		batchController.Kafka = manager
		go manager.Run(ctx)
		log.Printf("[KAFKA] coordinator conectado a %s", brokers)
	}

	server := &http.Server{Addr: ":9000", Handler: routes.SetupRoutes(batchController)}
	serverErrors := make(chan error, 1)
	go func() { serverErrors <- server.ListenAndServe() }()
	log.Println("Coordinator HTTP :9000; Consul + gRPC + Kafka (si está configurado)")
	select {
	case <-ctx.Done():
	case err := <-serverErrors:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("[COORDINATOR] error HTTP: %v", err)
		}
	}
	stop()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Printf("[COORDINATOR] error de apagado HTTP: %v", err)
		_ = server.Close()
	}
}
