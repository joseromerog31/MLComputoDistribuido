package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrBusy = errors.New("job processing lease active")
var ErrFinished = errors.New("job already finished")

type Prediction struct {
	ID         int64   `json:"id"`
	Prediction float64 `json:"prediction"`
}
type Distribution struct {
	Worker    string `json:"worker"`
	Processed int    `json:"processed"`
}
type Job struct {
	JobID          string         `json:"job_id"`
	Status         string         `json:"status"`
	TotalRecords   int            `json:"total_records"`
	TasksTotal     int            `json:"tasks_total"`
	TasksCompleted int            `json:"tasks_completed"`
	WorkersUsed    int            `json:"workers_used"`
	Distribution   []Distribution `json:"distribution"`
	Predictions    []Prediction   `json:"predictions"`
	Error          string         `json:"error,omitempty"`
}

const Schema = `CREATE TABLE IF NOT EXISTS ml_jobs (
 id TEXT PRIMARY KEY,
 status TEXT NOT NULL CHECK (status IN ('queued','processing','completed','failed')),
 requested_limit INT NOT NULL CHECK (requested_limit BETWEEN 1 AND 5000),
 total_records INT NOT NULL DEFAULT 0,
 tasks_total INT NOT NULL DEFAULT 0,
 tasks_completed INT NOT NULL DEFAULT 0,
 workers_used INT NOT NULL DEFAULT 0,
 distribution JSONB NOT NULL DEFAULT '[]'::jsonb,
 predictions JSONB NOT NULL DEFAULT '[]'::jsonb,
 error TEXT NOT NULL DEFAULT '',
 attempts INT NOT NULL DEFAULT 0,
 lease_until TIMESTAMPTZ,
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
)`

func Init(ctx context.Context, db *pgxpool.Pool) error { _, err := db.Exec(ctx, Schema); return err }
func Create(ctx context.Context, db *pgxpool.Pool, id string, limit int) error {
	_, err := db.Exec(ctx, "INSERT INTO ml_jobs(id,status,requested_limit) VALUES($1,'queued',$2)", id, limit)
	return err
}
func Get(ctx context.Context, db *pgxpool.Pool, id string) (Job, error) {
	var j Job
	var dist, preds []byte
	err := db.QueryRow(ctx, `SELECT id,status,total_records,tasks_total,tasks_completed,workers_used,distribution,predictions,error FROM ml_jobs WHERE id=$1`, id).Scan(&j.JobID, &j.Status, &j.TotalRecords, &j.TasksTotal, &j.TasksCompleted, &j.WorkersUsed, &dist, &preds, &j.Error)
	if err != nil {
		return j, err
	}
	if err := json.Unmarshal(dist, &j.Distribution); err != nil {
		return j, err
	}
	if err := json.Unmarshal(preds, &j.Predictions); err != nil {
		return j, err
	}
	return j, nil
}

// Claim es atómico entre todas las réplicas. El lease permite retomar un job tras un crash.
func Claim(ctx context.Context, db *pgxpool.Pool, id string) (bool, error) {
	var claimed string
	err := db.QueryRow(ctx, `UPDATE ml_jobs SET status='processing',attempts=attempts+1,lease_until=now()+interval '5 minutes',updated_at=now()
 WHERE id=$1 AND attempts<3 AND (status='queued' OR (status='processing' AND lease_until < now())) RETURNING id`, id).Scan(&claimed)
	if err == nil {
		return true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	var status string
	var expired bool
	var attempts int
	err = db.QueryRow(ctx, `SELECT status, COALESCE(lease_until > now(),false),attempts FROM ml_jobs WHERE id=$1`, id).Scan(&status, &expired, &attempts)
	if err != nil {
		return false, err
	}
	if status == "completed" || status == "failed" {
		return false, ErrFinished
	}
	if expired {
		return false, ErrBusy
	}
	if attempts >= 3 {
		if err := Fail(ctx, db, id, "reintentos agotados tras reinicios del coordinador"); err != nil {
			return false, err
		}
		return false, ErrFinished
	}
	return false, fmt.Errorf("estado inválido: %s", status)
}
func Complete(ctx context.Context, db *pgxpool.Pool, id string, dist []Distribution, preds []Prediction, total int) error {
	d, err := json.Marshal(dist)
	if err != nil {
		return err
	}
	p, err := json.Marshal(preds)
	if err != nil {
		return err
	}
	tag, err := db.Exec(ctx, `UPDATE ml_jobs SET status='completed',total_records=$2,tasks_total=$3,tasks_completed=$3,workers_used=$3,distribution=$4,predictions=$5,lease_until=NULL,updated_at=now() WHERE id=$1 AND status='processing'`, id, total, len(dist), d, p)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("job %s ya no está en processing", id)
	}
	return nil
}
func Fail(ctx context.Context, db *pgxpool.Pool, id string, reason string) error {
	_, err := db.Exec(ctx, `UPDATE ml_jobs SET status='failed',error=$2,lease_until=NULL,updated_at=now() WHERE id=$1 AND status<>'completed'`, id, reason)
	return err
}
