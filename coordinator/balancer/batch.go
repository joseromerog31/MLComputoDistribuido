package balancer

import (
	"context"
	"fmt"
	"sync"
	"time"

	"worker/pb"
)

// Los DTO HTTP del Coordinator se mantienen como estaban.
type PredictionRecord struct {
	ID                int64   `json:"id"`
	HomeAvgGoalsLast5 float64 `json:"home_avg_goals_last5"`
}

type BatchRequest struct {
	Records []PredictionRecord `json:"records"`
}

type Prediction struct {
	ID         int64   `json:"id"`
	Prediction float64 `json:"prediction"`
}

type WorkerResponse struct {
	Worker      string       `json:"worker"`
	Processed   int          `json:"processed"`
	Predictions []Prediction `json:"predictions"`
}

type BatchResponse struct {
	TotalRecords int              `json:"total_records"`
	WorkersUsed  int              `json:"workers_used"`
	Distribution []WorkerResponse `json:"distribution"`
	Predictions  []Prediction     `json:"predictions"`
}

func (lb *LoadBalancer) GetHealthyBackends() []*Backend {
	healthy := make([]*Backend, 0, len(lb.Backends))
	for _, backend := range lb.Backends {
		if backend.IsAlive() {
			healthy = append(healthy, backend)
		}
	}
	return healthy
}

// Mantiene el reparto equilibrado que ya usaba el proyecto.
func splitBatch(records []PredictionRecord, workers int) [][]PredictionRecord {
	if len(records) == 0 || workers <= 0 {
		return nil
	}
	if workers > len(records) {
		workers = len(records)
	}
	chunks := make([][]PredictionRecord, workers)
	baseSize := len(records) / workers
	remainder := len(records) % workers
	start := 0
	for i := 0; i < workers; i++ {
		size := baseSize
		if i < remainder {
			size++
		}
		end := start + size
		chunks[i] = records[start:end]
		start = end
	}
	return chunks
}

// Ahora transmite mensajes Protobuf por gRPC, no JSON por HTTP.
func sendChunk(backend *Backend, records []PredictionRecord) (WorkerResponse, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	request := &pb.BatchRequest{Records: make([]*pb.PredictionRecord, 0, len(records))}
	for _, record := range records {
		request.Records = append(request.Records, &pb.PredictionRecord{
			Id: record.ID, HomeAvgGoalsLast5: record.HomeAvgGoalsLast5,
		})
	}

	response, err := backend.Client.PredictBatch(ctx, request)
	if err != nil {
		backend.SetAlive(false) // Se recuperara en el siguiente health check.
		return WorkerResponse{}, fmt.Errorf("gRPC PredictBatch a %s: %w", backend.Name, err)
	}
	if response == nil || int(response.GetProcessed()) != len(records) || len(response.GetPredictions()) != len(records) {
		backend.SetAlive(false)
		return WorkerResponse{}, fmt.Errorf("%s devolvio una cantidad incorrecta de predicciones", backend.Name)
	}

	predictions := make([]Prediction, 0, len(response.GetPredictions()))
	for _, p := range response.GetPredictions() {
		if p == nil {
			return WorkerResponse{}, fmt.Errorf("%s devolvio una prediccion nula", backend.Name)
		}
		predictions = append(predictions, Prediction{
			ID: p.GetId(), Prediction: p.GetPrediction(),
		})
	}
	return WorkerResponse{
		Worker: response.GetWorker(), Processed: int(response.GetProcessed()), Predictions: predictions,
	}, nil
}

func (lb *LoadBalancer) DistributeBatch(records []PredictionRecord) (BatchResponse, error) {
	if len(records) == 0 {
		return BatchResponse{}, fmt.Errorf("batch vacio")
	}

	backends := lb.GetHealthyBackends()
	if len(backends) == 0 {
		return BatchResponse{}, fmt.Errorf("no hay workers gRPC disponibles")
	}
	workerCount := len(backends)
	if workerCount > len(records) {
		workerCount = len(records)
	}
	backends = backends[:workerCount]
	chunks := splitBatch(records, workerCount)

	results := make([]WorkerResponse, workerCount)
	errors := make([]error, workerCount)
	var wg sync.WaitGroup
	for i := 0; i < workerCount; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			results[index], errors[index] = sendChunk(backends[index], chunks[index])
		}(i)
	}
	wg.Wait()

	allPredictions := make([]Prediction, 0, len(records))
	for i, workerErr := range errors {
		if workerErr != nil {
			return BatchResponse{}, fmt.Errorf("error en %s: %w", backends[i].Name, workerErr)
		}
		allPredictions = append(allPredictions, results[i].Predictions...)
	}
	return BatchResponse{
		TotalRecords: len(records), WorkersUsed: workerCount,
		Distribution: results, Predictions: allPredictions,
	}, nil
}
