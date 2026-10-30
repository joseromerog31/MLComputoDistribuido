package kafkamq

import (
	"testing"

	"coordinator/balancer"
)

func TestJobCompletesAndIgnoresDuplicate(t *testing.T) {
	id := "job-test"
	m := &Manager{jobs: map[string]*jobState{
		id: {
			view:          JobView{JobID: id, Status: "queued", TotalRecords: 3, TasksTotal: 2},
			seenTasks:     map[string]bool{},
			expectedSizes: map[string]int{"t1": 2, "t2": 1},
			workers:       map[string]bool{},
		},
	}}
	r1 := Result{JobID: id, TaskID: "t1", Worker: "worker-1", Processed: 2,
		Predictions: []balancer.Prediction{{ID: 1}, {ID: 2}}}
	m.accept(r1)
	m.accept(r1) // Un offset reentregado no debe duplicar resultados.
	view, found := m.Get(id)
	if !found || view.Status != "processing" || view.TasksCompleted != 1 || len(view.Predictions) != 2 {
		t.Fatalf("estado parcial inválido: %+v", view)
	}
	m.accept(Result{JobID: id, TaskID: "t2", Worker: "worker-2", Processed: 1,
		Predictions: []balancer.Prediction{{ID: 3}}})
	view, _ = m.Get(id)
	if view.Status != "completed" || view.WorkersUsed != 2 || view.TasksCompleted != 2 || len(view.Predictions) != 3 {
		t.Fatalf("estado final inválido: %+v", view)
	}
}

func TestJobFailsOnWorkerError(t *testing.T) {
	m := &Manager{jobs: map[string]*jobState{
		"x": {
			view:      JobView{JobID: "x", Status: "queued", TasksTotal: 1},
			seenTasks: map[string]bool{}, expectedSizes: map[string]int{"a": 1}, workers: map[string]bool{},
		},
	}}
	m.accept(Result{JobID: "x", TaskID: "a", Worker: "worker-1", Error: "error simulado"})
	v, _ := m.Get("x")
	if v.Status != "failed" || v.Error == "" {
		t.Fatalf("esperaba fallo: %+v", v)
	}
}
