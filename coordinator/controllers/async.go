package controllers

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"sync"

	"coordinator/kafkamq"
	"coordinator/models"
)

// JobStore es temporal (memoria). Se mantiene separado del broker.
type Job struct {
	ID             string           `json:"job_id"`
	Status         string           `json:"status"`
	ExpectedTasks  int              `json:"expected_tasks"`
	CompletedTasks int              `json:"completed_tasks"`
	TotalRecords   int              `json:"total_records"`
	Processed      int              `json:"processed"`
	Results        []kafkamq.Result `json:"results"`
	Error          string           `json:"error,omitempty"`
	completedIDs   map[string]bool
}

type JobStore struct {
	mu   sync.RWMutex
	jobs map[string]*Job
}

func NewJobStore() *JobStore {
	return &JobStore{jobs: make(map[string]*Job)}
}

func (s *JobStore) Create(id string, nTasks, nRecords int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.jobs[id] = &Job{
		ID: id, Status: "queued", ExpectedTasks: nTasks,
		TotalRecords: nRecords, Results: []kafkamq.Result{},
		completedIDs: make(map[string]bool),
	}
}

func (s *JobStore) Fail(id string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if job := s.jobs[id]; job != nil {
		job.Status = "failed"
		job.Error = err.Error()
	}
}

// TaskID hace que los resultados repetidos no se cuenten dos veces.
func (s *JobStore) Apply(result kafkamq.Result) {
	s.mu.Lock()
	defer s.mu.Unlock()
	job := s.jobs[result.JobID]
	if job == nil || job.completedIDs[result.TaskID] {
		return
	}
	job.completedIDs[result.TaskID] = true
	job.CompletedTasks++
	job.Processed += result.Processed
	job.Results = append(job.Results, result)
	if result.Error != "" {
		job.Status = "failed"
		job.Error = fmt.Sprintf("%s: %s", result.TaskID, result.Error)
	} else if job.Status != "failed" {
		job.Status = "running"
	}
	if job.CompletedTasks == job.ExpectedTasks && job.Status != "failed" {
		job.Status = "completed"
	}
}

func (s *JobStore) Get(id string) (Job, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	current, ok := s.jobs[id]
	if !ok {
		return Job{}, false
	}
	result := *current
	result.Results = append([]kafkamq.Result(nil), current.Results...)
	for i := range result.Results {
		result.Results[i].Predictions = append([]kafkamq.Prediction(nil), current.Results[i].Predictions...)
	}
	sort.Slice(result.Results, func(i, j int) bool {
		return result.Results[i].TaskID < result.Results[j].TaskID
	})
	result.completedIDs = nil
	return result, true
}

type AsyncController struct {
	PartidoModel *models.PartidoModel
	Broker       *kafkamq.Broker
	Jobs         *JobStore
}

func NewAsyncController(model *models.PartidoModel, broker *kafkamq.Broker) *AsyncController {
	return &AsyncController{PartidoModel: model, Broker: broker, Jobs: NewJobStore()}
}

func (c *AsyncController) Submit(w http.ResponseWriter, r *http.Request) {
	var request PredictBatchRequest // Reutiliza la estructura del endpoint actual.
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, "JSON inválido: "+err.Error(), http.StatusBadRequest)
		return
	}
	if request.Limit == 0 {
		request.Limit = 300
	}
	if request.Limit < 1 || request.Limit > 5000 {
		http.Error(w, "limit debe estar entre 1 y 5000", http.StatusBadRequest)
		return
	}
	partidos, err := c.PartidoModel.GetBatch(request.Limit)
	if err != nil {
		http.Error(w, "Error consultando PostgreSQL: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if len(partidos) == 0 {
		http.Error(w, "No se encontraron registros", http.StatusNotFound)
		return
	}
	var idBytes [16]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		http.Error(w, "Error generando job_id", http.StatusInternalServerError)
		return
	}
	jobID := hex.EncodeToString(idBytes[:])

	// Tres tareas equilibradas para tres particiones. Si hay menos workers,
	// Kafka reasigna las particiones a los consumidores que siguen activos.
	chunkSize := (len(partidos) + 2) / 3
	var tasks []kafkamq.Task
	for start := 0; start < len(partidos); start += chunkSize {
		end := start + chunkSize
		if end > len(partidos) {
			end = len(partidos)
		}
		tasks = append(tasks, kafkamq.Task{
			JobID:   jobID,
			TaskID:  jobID + "-" + strconv.Itoa(len(tasks)+1),
			Records: partidos[start:end],
		})
	}

	c.Jobs.Create(jobID, len(tasks), len(partidos))
	if err := c.Broker.Publish(r.Context(), tasks); err != nil {
		c.Jobs.Fail(jobID, err)
		http.Error(w, "No se pudieron publicar las tareas en Kafka: "+err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Location", "/jobs/"+jobID)
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"job_id": jobID, "status": "queued", "total_records": len(partidos),
		"tasks": len(tasks), "status_url": "/jobs/" + jobID,
	})
}

func (c *AsyncController) Get(w http.ResponseWriter, r *http.Request) {
	job, ok := c.Jobs.Get(r.PathValue("id"))
	if !ok {
		http.Error(w, "Job no encontrado", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(job)
}
