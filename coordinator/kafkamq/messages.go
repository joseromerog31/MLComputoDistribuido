package kafkamq

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"time"

	"coordinator/models"

	"github.com/segmentio/kafka-go"
)

const (
	RequestsTopic = "ml.predictions.requests"
	ResultsTopic  = "ml.predictions.results"
)

// El mensaje contiene los datos necesarios para procesar un fragmento del batch.
type Task struct {
	JobID   string                  `json:"job_id"`
	TaskID  string                  `json:"task_id"`
	Records []models.PartidoFeature `json:"records"`
}

type Prediction struct {
	ID         int64   `json:"id"`
	Prediction float64 `json:"prediction"`
}

type Result struct {
	JobID       string       `json:"job_id"`
	TaskID      string       `json:"task_id"`
	Worker      string       `json:"worker"`
	Processed   int          `json:"processed"`
	Predictions []Prediction `json:"predictions,omitempty"`
	Error       string       `json:"error,omitempty"`
}

type Broker struct {
	requests *kafka.Writer
	results  *kafka.Reader
}

func NewBroker(brokers string) *Broker {
	servers := strings.Split(brokers, ",")
	return &Broker{
		requests: &kafka.Writer{
			Addr:         kafka.TCP(servers...),
			Topic:        RequestsTopic,
			Balancer:     &kafka.RoundRobin{},
			RequiredAcks: kafka.RequireAll,
			WriteTimeout: 15 * time.Second,
			BatchSize:    1,
		},
		results: kafka.NewReader(kafka.ReaderConfig{
			Brokers:     servers,
			Topic:       ResultsTopic,
			GroupID:     "ml-coordinator-results",
			MinBytes:    1,
			MaxBytes:    10e6,
			StartOffset: kafka.FirstOffset,
		}),
	}
}

// WriteMessages espera el acuse de Kafka, pero no espera la ejecución del ML.
func (b *Broker) Publish(ctx context.Context, tasks []Task) error {
	messages := make([]kafka.Message, 0, len(tasks))
	for _, task := range tasks {
		payload, err := json.Marshal(task)
		if err != nil {
			return err
		}
		messages = append(messages, kafka.Message{
			Key:   []byte(task.TaskID),
			Value: payload,
		})
	}
	return b.requests.WriteMessages(ctx, messages...)
}

// El Coordinator escucha los resultados independientemente de la petición HTTP.
func (b *Broker) ConsumeResults(ctx context.Context, onResult func(Result)) {
	for {
		msg, err := b.results.FetchMessage(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("[KAFKA] error leyendo resultados: %v", err)
			time.Sleep(time.Second)
			continue
		}
		var result Result
		if err := json.Unmarshal(msg.Value, &result); err != nil {
			log.Printf("[KAFKA] resultado JSON inválido: %v", err)
		} else {
			onResult(result)
		}
		if err := b.results.CommitMessages(ctx, msg); err != nil {
			log.Printf("[KAFKA] error confirmando resultado: %v", err)
		}
	}
}

func (b *Broker) Close() {
	_ = b.requests.Close()
	_ = b.results.Close()
}
