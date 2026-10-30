package controllers

import (
	"encoding/json"
	"net/http"

	"coordinator/balancer"
	"coordinator/discovery"
	"coordinator/kafkamq"
	"coordinator/models"
)

// BatchController coordina PostgreSQL -> workers -> predicciones.
// Mantiene gRPC para la ruta síncrona y Kafka para la asíncrona.
type BatchController struct {
	PartidoModel *models.PartidoModel
	Discovery    *discovery.Client
	Kafka        *kafkamq.Manager
}

type PredictBatchRequest struct {
	Limit int `json:"limit"`
}

func (c *BatchController) PredictBatch(w http.ResponseWriter, r *http.Request) {
	var request PredictBatchRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, "JSON inválido", http.StatusBadRequest)
		return
	}
	if request.Limit == 0 {
		request.Limit = 300
	}
	if request.Limit < 1 {
		http.Error(w, "limit debe ser mayor a 0", http.StatusBadRequest)
		return
	}
	if request.Limit > 5000 {
		http.Error(w, "limit máximo permitido: 5000", http.StatusBadRequest)
		return
	}
	backends, err := c.Discovery.HealthyWorkers(r.Context())
	if err != nil {
		http.Error(w, "Error consultando Consul: "+err.Error(), http.StatusBadGateway)
		return
	}
	// La consulta crea nuevos clientes gRPC por petición; liberar conexiones.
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
	records := make([]balancer.PredictionRecord, 0, len(partidos))
	for _, partido := range partidos {
		records = append(records, balancer.PredictionRecord{
			ID: partido.ID, HomeAvgGoalsLast5: partido.HomeAvgGoalsLast5,
		})
	}
	loadBalancer := balancer.NewLoadBalancer(backends)
	result, err := loadBalancer.DistributeBatch(records)
	if err != nil {
		http.Error(w, "Error distribuyendo batch: "+err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}
