package controllers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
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
