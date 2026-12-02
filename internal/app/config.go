package app

import (
	"os"
	"strings"
)

func Env(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
func Brokers() []string { return strings.Split(Env("KAFKA_BROKERS", "kafka:9092"), ",") }

const Topic = "ml.predictions.jobs"

type Request struct {
	JobID string `json:"job_id"`
	Limit int    `json:"limit"`
}
