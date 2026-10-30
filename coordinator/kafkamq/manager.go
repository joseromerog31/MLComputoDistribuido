// Package kafkamq conecta el Coordinator con los tópicos que consumen los workers.
// Implementación de demostración: los estados de jobs viven en memoria.
package kafkamq

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"coordinator/balancer"

	"github.com/segmentio/kafka-go"
)

const (
	requestsTopic = "ml.predictions.requests"
	resultsTopic  = "ml.predictions.results"
)

type Task struct {
	JobID   string                      `json:"job_id"`
	TaskID  string                      `json:"task_id"`
	Records []balancer.PredictionRecord `json:"records"`
}

type Result struct {
	JobID       string                `json:"job_id"`
	TaskID      string                `json:"task_id"`
	Worker      string                `json:"worker"`
	Processed   int                   `json:"processed"`
	Predictions []balancer.Prediction `json:"predictions,omitempty"`
	Error       string                `json:"error,omitempty"`
}

// JobView es la respuesta de GET /jobs/{id}.
type JobView struct {
	JobID          string                    `json:"job_id"`
	Status         string                    `json:"status"`
	TotalRecords   int                       `json:"total_records"`
	TasksTotal     int                       `json:"tasks_total"`
	TasksCompleted int                       `json:"tasks_completed"`
	WorkersUsed    int                       `json:"workers_used"`
	Distribution   []balancer.WorkerResponse `json:"distribution"`
	Predictions    []balancer.Prediction     `json:"predictions"`
	Error          string                    `json:"error,omitempty"`
}

type jobState struct {
	view          JobView
	seenTasks     map[string]bool
	expectedSizes map[string]int
	workers       map[string]bool
}

type Manager struct {
	writer *kafka.Writer
	reader *kafka.Reader
	mu     sync.RWMutex
	jobs   map[string]*jobState
}

func NewManager(brokers string) *Manager {
	servers := strings.Split(brokers, ",")
	for i := range servers {
		servers[i] = strings.TrimSpace(servers[i])
	}
	return &Manager{
		writer: &kafka.Writer{
			Addr: kafka.TCP(servers...), Topic: requestsTopic,
			Balancer: &kafka.RoundRobin{}, RequiredAcks: kafka.RequireAll,
			WriteTimeout: 15 * time.Second, BatchSize: 1,
		},
		// Un grupo estable evita perder mensajes mientras el Coordinator está apagado.
		// Solo debe existir una instancia de Coordinator para este almacenamiento local.
		reader: kafka.NewReader(kafka.ReaderConfig{
			Brokers: servers, Topic: resultsTopic, GroupID: "ml-coordinator-results",
			MinBytes: 1, MaxBytes: 10e6, StartOffset: kafka.FirstOffset,
		}),
		jobs: make(map[string]*jobState),
	}
}

func newID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// Submit divide un batch en tareas y las publica de forma asíncrona.
func (m *Manager) Submit(ctx context.Context, records []balancer.PredictionRecord, workers int) (JobView, error) {
	if len(records) == 0 || workers < 1 {
		return JobView{}, fmt.Errorf("registros o workers inválidos")
	}
	if workers > len(records) {
		workers = len(records)
	}
	id, err := newID()
	if err != nil {
		return JobView{}, err
	}
	jobID := "job-" + id
	view := JobView{
		JobID: jobID, Status: "queued", TotalRecords: len(records),
		TasksTotal: workers, Distribution: []balancer.WorkerResponse{},
		Predictions: []balancer.Prediction{},
	}
	state := &jobState{
		view: view, seenTasks: make(map[string]bool),
		expectedSizes: make(map[string]int), workers: make(map[string]bool),
	}
	messages := make([]kafka.Message, 0, workers)
	start := 0
	base, remainder := len(records)/workers, len(records)%workers
	for i := 0; i < workers; i++ {
		size := base
		if i < remainder {
			size++
		}
		end := start + size
		taskID := fmt.Sprintf("%s-t%d", jobID, i+1)
		state.expectedSizes[taskID] = size
		payload, err := json.Marshal(Task{
			JobID: jobID, TaskID: taskID, Records: records[start:end],
		})
		if err != nil {
			return JobView{}, err
		}
		messages = append(messages, kafka.Message{Key: []byte(taskID), Value: payload})
		start = end
	}

	// Registrar antes de publicar para aceptar resultados muy rápidos.
	m.mu.Lock()
	m.jobs[jobID] = state
	m.mu.Unlock()
	if err := m.writer.WriteMessages(ctx, messages...); err != nil {
		m.mu.Lock()
		state.view.Status = "failed"
		state.view.Error = "No se pudo confirmar la publicación de las tareas en Kafka: " + err.Error()
		view = state.view
		m.mu.Unlock()
		return view, err
	}
	log.Printf("[KAFKA] job %s: %d registros en %d tareas", jobID, len(records), workers)
	return m.GetOrEmpty(jobID), nil
}

func (m *Manager) Get(jobID string) (JobView, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	state, ok := m.jobs[jobID]
	if !ok {
		return JobView{}, false
	}
	// Copia para no exponer slices mutables mientras llegan resultados.
	view := state.view
	view.Predictions = append([]balancer.Prediction(nil), view.Predictions...)
	view.Distribution = append([]balancer.WorkerResponse(nil), view.Distribution...)
	return view, true
}

func (m *Manager) GetOrEmpty(jobID string) JobView {
	view, _ := m.Get(jobID)
	return view
}

func (m *Manager) accept(result Result) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state, ok := m.jobs[result.JobID]
	if !ok || state.seenTasks[result.TaskID] {
		return // Job antiguo, de otra instancia o duplicado por reentrega.
	}
	expected, exists := state.expectedSizes[result.TaskID]
	if !exists {
		return
	}
	state.seenTasks[result.TaskID] = true
	state.view.TasksCompleted++
	if result.Worker != "" {
		state.workers[result.Worker] = true
		state.view.WorkersUsed = len(state.workers)
	}
	if result.Error != "" {
		state.view.Status = "failed"
		state.view.Error = fmt.Sprintf("%s: %s", result.TaskID, result.Error)
	} else if result.Processed != expected || len(result.Predictions) != expected {
		state.view.Status = "failed"
		state.view.Error = fmt.Sprintf("%s entregó %d de %d predicciones", result.TaskID, len(result.Predictions), expected)
	} else {
		state.view.Distribution = append(state.view.Distribution, balancer.WorkerResponse{
			Worker: result.Worker, Processed: result.Processed,
			Predictions: result.Predictions,
		})
		state.view.Predictions = append(state.view.Predictions, result.Predictions...)
		if state.view.Status == "queued" {
			state.view.Status = "processing"
		}
	}
	if state.view.TasksCompleted == state.view.TasksTotal && state.view.Status != "failed" {
		state.view.Status = "completed"
	}
	log.Printf("[KAFKA] job %s: %d/%d tareas (%s)", result.JobID,
		state.view.TasksCompleted, state.view.TasksTotal, state.view.Status)
}

func (m *Manager) Run(ctx context.Context) {
	log.Printf("[KAFKA] coordinator leyendo resultados de %s", resultsTopic)
	for {
		message, err := m.reader.FetchMessage(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("[KAFKA] error leyendo resultados: %v", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
			continue
		}
		var result Result
		if err := json.Unmarshal(message.Value, &result); err == nil {
			m.accept(result)
		} else {
			log.Printf("[KAFKA] resultado JSON inválido: %v", err)
		}
		if err := m.reader.CommitMessages(ctx, message); err != nil && ctx.Err() == nil {
			log.Printf("[KAFKA] no se pudo confirmar offset: %v", err)
		}
	}
}

func (m *Manager) Close() {
	_ = m.reader.Close()
	_ = m.writer.Close()
}
