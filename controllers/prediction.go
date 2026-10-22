package controllers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os/exec"
)

type PredictionController struct {
	WorkerName string
	ScriptPath string
}

type PredictionRecord struct {
	ID                int64   `json:"id"`
	HomeAvgGoalsLast5 float64 `json:"home_avg_goals_last5"`
}

type PredictionBatchRequest struct {
	Records []PredictionRecord `json:"records"`
}

type Prediction struct {
	ID         int64   `json:"id"`
	Prediction float64 `json:"prediction"`
}

type PythonBatchResponse struct {
	Predictions []Prediction `json:"predictions"`
}

type WorkerBatchResponse struct {
	Worker      string       `json:"worker"`
	Processed   int          `json:"processed"`
	Predictions []Prediction `json:"predictions"`
}

// PredictRecords conserva una sola implementacion del procesamiento Python.
// Tanto HTTP (compatibilidad) como gRPC usan esta funcion.
func (c *PredictionController) PredictRecords(ctx context.Context, records []PredictionRecord) (WorkerBatchResponse, error) {
	if len(records) == 0 {
		return WorkerBatchResponse{}, errors.New("no se recibieron registros")
	}
	if len(records) > 5000 {
		return WorkerBatchResponse{}, errors.New("demasiados registros (maximo 5000)")
	}

	payload, err := json.Marshal(PredictionBatchRequest{Records: records})
	if err != nil {
		return WorkerBatchResponse{}, fmt.Errorf("serializando registros: %w", err)
	}

	cmd := exec.CommandContext(ctx, "python3", c.ScriptPath)
	cmd.Stdin = bytes.NewReader(payload)
	output, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return WorkerBatchResponse{}, ctx.Err()
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			log.Printf("[%s] Error Python: %s", c.WorkerName, bytes.TrimSpace(exitErr.Stderr))
		}
		return WorkerBatchResponse{}, fmt.Errorf("ejecutando el modelo de Python: %w", err)
	}

	var pythonResponse PythonBatchResponse
	if err := json.Unmarshal(output, &pythonResponse); err != nil {
		return WorkerBatchResponse{}, fmt.Errorf("interpretando respuesta de Python: %w", err)
	}
	if len(pythonResponse.Predictions) != len(records) {
		return WorkerBatchResponse{}, fmt.Errorf("Python devolvio %d predicciones para %d registros", len(pythonResponse.Predictions), len(records))
	}
	return WorkerBatchResponse{
		Worker:      c.WorkerName,
		Processed:   len(records),
		Predictions: pythonResponse.Predictions,
	}, nil
}

// El endpoint HTTP permanece para compatibilidad, pero el Coordinator ya no lo utiliza.
func (c *PredictionController) PredictBatch(w http.ResponseWriter, r *http.Request) {
	var request PredictionBatchRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&request); err != nil {
		http.Error(w, "JSON invalido", http.StatusBadRequest)
		return
	}
	if len(request.Records) == 0 || len(request.Records) > 5000 {
		http.Error(w, "records debe contener entre 1 y 5000 elementos", http.StatusBadRequest)
		return
	}

	result, err := c.PredictRecords(r.Context(), request.Records)
	if err != nil {
		log.Printf("[%s] %v", c.WorkerName, err)
		http.Error(w, "Error ejecutando el modelo", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(result); err != nil {
		log.Printf("[%s] Error enviando respuesta: %v", c.WorkerName, err)
	}
}
