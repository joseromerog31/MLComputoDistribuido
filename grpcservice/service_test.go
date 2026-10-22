package grpcservice

import (
	"context"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"worker/controllers"
	"worker/pb"
)

func TestHealth(t *testing.T) {
	s := &Server{Controller: &controllers.PredictionController{WorkerName: "worker-test"}}
	response, err := s.Health(context.Background(), &pb.HealthRequest{})
	if err != nil || response.GetStatus() != "ok" || response.GetWorker() != "worker-test" {
		t.Fatalf("Health inesperado: response=%v err=%v", response, err)
	}
}

func TestPredictBatchEmpty(t *testing.T) {
	s := &Server{Controller: &controllers.PredictionController{WorkerName: "worker-test"}}
	_, err := s.PredictBatch(context.Background(), &pb.BatchRequest{})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("esperaba InvalidArgument, recibi: %v", err)
	}
}
