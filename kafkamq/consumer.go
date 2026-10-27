package kafkamq

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"worker/controllers"

	"github.com/segmentio/kafka-go"
)

const (
	RequestsTopic = "ml.predictions.requests"
	ResultsTopic  = "ml.predictions.results"
	ErrorsTopic   = "ml.predictions.errors"
)

type Task struct {
	JobID   string                         `json:"job_id"`
	TaskID  string                         `json:"task_id"`
	Records []controllers.PredictionRecord `json:"records"`
}

type Result struct {
	JobID       string                   `json:"job_id"`
	TaskID      string                   `json:"task_id"`
	Worker      string                   `json:"worker"`
	Processed   int                      `json:"processed"`
	Predictions []controllers.Prediction `json:"predictions,omitempty"`
	Error       string                   `json:"error,omitempty"`
}

type Consumer struct {
	reader  *kafka.Reader
	results *kafka.Writer
	errors  *kafka.Writer
	ctrl    *controllers.PredictionController
	name    string
}

func NewConsumer(brokers, name string, ctrl *controllers.PredictionController) *Consumer {
	servers := strings.Split(brokers, ",")
	writer := func(topic string) *kafka.Writer {
		return &kafka.Writer{
			Addr: kafka.TCP(servers...), Topic: topic,
			Balancer: &kafka.RoundRobin{}, RequiredAcks: kafka.RequireAll,
			WriteTimeout: 15 * time.Second, BatchSize: 1,
		}
	}
	return &Consumer{
		reader: kafka.NewReader(kafka.ReaderConfig{
			Brokers: servers, Topic: RequestsTopic, GroupID: "ml-workers",
			MinBytes: 1, MaxBytes: 10e6, StartOffset: kafka.FirstOffset,
		}),
		results: writer(ResultsTopic),
		errors:  writer(ErrorsTopic),
		ctrl:    ctrl, name: name,
	}
}

// Reutiliza exactamente el handler actual, ejecutándolo dentro del proceso.
// No hace una llamada HTTP por red ni modifica las rutas existentes.
func (c *Consumer) predict(ctx context.Context, task Task) (controllers.WorkerBatchResponse, error) {
	payload, err := json.Marshal(controllers.PredictionBatchRequest{Records: task.Records})
	if err != nil {
		return controllers.WorkerBatchResponse{}, err
	}
	req := httptest.NewRequest(http.MethodPost, "/predict-batch", bytes.NewReader(payload)).WithContext(ctx)
	rec := httptest.NewRecorder()
	c.ctrl.PredictBatch(rec, req)
	if rec.Code != http.StatusOK {
		return controllers.WorkerBatchResponse{}, fmt.Errorf("predicción: HTTP %d: %s", rec.Code, strings.TrimSpace(rec.Body.String()))
	}
	var out controllers.WorkerBatchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		return out, err
	}
	return out, nil
}

func (c *Consumer) write(ctx context.Context, writer *kafka.Writer, result Result) error {
	payload, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return writer.WriteMessages(ctx, kafka.Message{
		Key: []byte(result.TaskID), Value: payload,
	})
}

func (c *Consumer) execute(ctx context.Context, task Task) error {
	result := Result{JobID: task.JobID, TaskID: task.TaskID, Worker: c.name}
	prediction, err := c.predict(ctx, task)
	if err != nil {
		result.Error = err.Error()
		// Mensaje de error para inspección y posible reprocesamiento manual.
		if err := c.write(ctx, c.errors, result); err != nil {
			return fmt.Errorf("error publicando mensaje de fallo: %w", err)
		}
	} else {
		result.Processed = prediction.Processed
		result.Predictions = prediction.Predictions
	}
	// Confirmar la tarea de entrada únicamente DESPUÉS de publicar el resultado.
	return c.write(ctx, c.results, result)
}

func (c *Consumer) Run(ctx context.Context) {
	defer c.reader.Close()
	defer c.results.Close()
	defer c.errors.Close()
	log.Printf("[KAFKA] %s consumiendo tópico %s (grupo ml-workers)", c.name, RequestsTopic)
	for {
		message, err := c.reader.FetchMessage(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("[KAFKA] %s lectura fallida: %v", c.name, err)
			time.Sleep(time.Second)
			continue
		}
		var task Task
		if err := json.Unmarshal(message.Value, &task); err != nil || task.JobID == "" || task.TaskID == "" {
			// Si el mensaje es corrupto, archivarlo en el tópico de errores.
			if err == nil {
				err = fmt.Errorf("job_id o task_id ausente")
			}
			log.Printf("[KAFKA] mensaje inválido: %v", err)
			for {
				if ctx.Err() != nil {
					return
				}
				if writeErr := c.errors.WriteMessages(ctx, kafka.Message{Key: message.Key, Value: message.Value}); writeErr == nil {
					break
				}
				time.Sleep(2 * time.Second)
			}
		} else {
			log.Printf("[KAFKA] %s inicia %s: %d registros", c.name, task.TaskID, len(task.Records))
			for {
				if ctx.Err() != nil {
					return
				}
				if err = c.execute(ctx, task); err == nil {
					break
				}
				log.Printf("[KAFKA] %s reintentando publicación de %s: %v", c.name, task.TaskID, err)
				select {
				case <-ctx.Done():
					return
				case <-time.After(2 * time.Second):
				}
			}
			log.Printf("[KAFKA] %s completó %s", c.name, task.TaskID)
		}
		if err := c.reader.CommitMessages(ctx, message); err != nil {
			log.Printf("[KAFKA] no se confirmó offset: %v", err)
		}
	}
}
