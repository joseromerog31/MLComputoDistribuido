package grpcservice

import (
	"context"
	"errors"
	"log"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"worker/controllers"
	"worker/pb"
)

type Server struct {
	pb.UnimplementedPredictionServiceServer
	Controller *controllers.PredictionController
}

func (s *Server) Health(ctx context.Context, _ *pb.HealthRequest) (*pb.HealthResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	return &pb.HealthResponse{Status: "ok", Worker: s.Controller.WorkerName}, nil
}

func (s *Server) PredictBatch(ctx context.Context, request *pb.BatchRequest) (*pb.WorkerResponse, error) {
	if request == nil || len(request.GetRecords()) == 0 {
		return nil, status.Error(codes.InvalidArgument, "batch vacio")
	}
	if len(request.GetRecords()) > 5000 {
		return nil, status.Error(codes.InvalidArgument, "maximo 5000 registros")
	}

	records := make([]controllers.PredictionRecord, 0, len(request.GetRecords()))
	for _, record := range request.GetRecords() {
		if record == nil {
			return nil, status.Error(codes.InvalidArgument, "registro nulo")
		}
		records = append(records, controllers.PredictionRecord{
			ID: record.GetId(), HomeAvgGoalsLast5: record.GetHomeAvgGoalsLast5(),
		})
	}

	result, err := s.Controller.PredictRecords(ctx, records)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, status.FromContextError(err).Err()
		}
		log.Printf("[GRPC] Error modelo %s: %v", s.Controller.WorkerName, err)
		return nil, status.Error(codes.Internal, "no se pudo ejecutar el modelo de ML")
	}

	predictions := make([]*pb.Prediction, 0, len(result.Predictions))
	for _, item := range result.Predictions {
		predictions = append(predictions, &pb.Prediction{
			Id: item.ID, Prediction: item.Prediction,
		})
	}
	return &pb.WorkerResponse{
		Worker: result.Worker, Processed: int32(result.Processed), Predictions: predictions,
	}, nil
}
