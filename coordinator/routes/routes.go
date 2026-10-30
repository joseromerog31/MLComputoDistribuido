package routes

import (
	"net/http"

	"coordinator/controllers"
)

func SetupRoutes(batchController *controllers.BatchController) *http.ServeMux {
	router := http.NewServeMux()
	router.HandleFunc("POST /predict-batch", batchController.PredictBatch)
	// Kafka: HTTP 202 con job_id; después GET /jobs/{id}.
	router.HandleFunc("POST /predict-batch-async", batchController.PredictBatchAsync)
	router.HandleFunc("GET /jobs/{id}", batchController.GetJob)
	router.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok","service":"coordinator"}`))
	})
	return router
}
