package controllers

import (
	"testing"

	"coordinator/kafkamq"
)

func TestJobStoreCompletesAndDeduplicates(t *testing.T) {
	store := NewJobStore()
	store.Create("job-1", 3, 6)
	r := kafkamq.Result{
		JobID: "job-1", TaskID: "job-1-1", Worker: "worker-1",
		Processed:   2,
		Predictions: []kafkamq.Prediction{{ID: 1, Prediction: 1.5}},
	}
	store.Apply(r)
	store.Apply(r)
	store.Apply(kafkamq.Result{JobID: "job-1", TaskID: "job-1-2", Worker: "worker-2", Processed: 2})
	store.Apply(kafkamq.Result{JobID: "job-1", TaskID: "job-1-3", Worker: "worker-3", Processed: 2})
	job, ok := store.Get("job-1")
	if !ok || job.Status != "completed" || job.CompletedTasks != 3 || job.Processed != 6 {
		t.Fatalf("estado incorrecto: %+v", job)
	}
}

func TestJobStoreRecordsFailure(t *testing.T) {
	store := NewJobStore()
	store.Create("job-2", 1, 3)
	store.Apply(kafkamq.Result{JobID: "job-2", TaskID: "job-2-1", Error: "falló Python"})
	job, _ := store.Get("job-2")
	if job.Status != "failed" || job.Error == "" {
		t.Fatalf("se esperaba failed, se obtuvo: %+v", job)
	}
}
