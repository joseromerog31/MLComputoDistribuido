package controllers

import (
	"encoding/json"
	"log"
	"net/http"

	"coordinator/balancer"
)

// PredictBatchAsync expone la vía asíncrona, sin cambiar /predict-batch (gRPC).
func (c *BatchController) PredictBatchAsync(w http.ResponseWriter, r *http.Request) {
	if c.Kafka == nil {
		http.Error(w, "Kafka no está configurado (KAFKA_BROKERS)", http.StatusServiceUnavailable)
		return
	}
	var request PredictBatchRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&request); err != nil {
		http.Error(w, "JSON inválido", http.StatusBadRequest)
		return
	}
	if request.Limit == 0 {
		request.Limit = 300
	}
	if request.Limit < 1 || request.Limit > 5000 {
		http.Error(w, "limit debe estar entre 1 y 5000", http.StatusBadRequest)
		return
	}
	backends, err := c.Discovery.HealthyWorkers(r.Context())
	if err != nil {
		http.Error(w, "Error consultando Consul: "+err.Error(), http.StatusBadGateway)
		return
	}
	// Cada consulta a Consul crea conexiones gRPC; cerrarlas aunque aquí usemos Kafka.
	defer func() {
		for _, backend := range backends {
			_ = backend.Conn.Close()
		}
	}()
	if len(backends) == 0 {
		http.Error(w, "No hay workers saludables registrados en Consul", http.StatusServiceUnavailable)
		return
	}
	partidos, err := c.PartidoModel.GetBatch(request.Limit)
	if err != nil {
		http.Error(w, "Error consultando PostgreSQL: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if len(partidos) == 0 {
		http.Error(w, "No se encontraron registros para procesar", http.StatusNotFound)
		return
	}
	features := make([]balancer.PredictionRecord, 0, len(partidos))
	for _, partido := range partidos {
		features = append(features, balancer.PredictionRecord{
			ID: partido.ID, HomeAvgGoalsLast5: partido.HomeAvgGoalsLast5,
		})
	}
	job, err := c.Kafka.Submit(r.Context(), features, len(backends))
	if err != nil {
		log.Printf("[KAFKA] no se publicó el batch: %v", err)
		http.Error(w, "No se pudo publicar el job en Kafka: "+err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Location", "/jobs/"+job.JobID)
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(job)
}

func (c *BatchController) GetJob(w http.ResponseWriter, r *http.Request) {
	if c.Kafka == nil {
		http.Error(w, "Kafka no está configurado", http.StatusServiceUnavailable)
		return
	}
	job, ok := c.Kafka.Get(r.PathValue("id"))
	if !ok {
		http.Error(w, "Job no encontrado", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(job)
}
