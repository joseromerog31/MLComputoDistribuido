package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"worker/internal/app"
	"worker/internal/store"
	"worker/internal/telemetry"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
)

var received = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "ml_jobs_submitted_total", Help: "Jobs accepted by API"}, []string{"outcome"})

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	shutdown, err := telemetry.Init(ctx, "ml-api")
	if err != nil {
		panic(err)
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = shutdown(c)
	}()
	prometheus.MustRegister(received)
	db, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		panic(err)
	}
	defer db.Close()
	if err := db.Ping(ctx); err != nil {
		panic(err)
	}
	if err := store.Init(ctx, db); err != nil {
		panic(err)
	}
	producer := &kafka.Writer{Addr: kafka.TCP(app.Brokers()...), Topic: app.Topic, Balancer: &kafka.Hash{}, RequiredAcks: kafka.RequireAll, Async: false}
	defer producer.Close()
	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.Handler())
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("/jobs/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", 405)
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/jobs/")
		if id == "" || strings.Contains(id, "/") {
			http.Error(w, "invalid job id", 400)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		j, err := store.Get(ctx, db, id)
		if errors.Is(err, pgx.ErrNoRows) {
			http.Error(w, "job not found", 404)
			return
		}
		if err != nil {
			http.Error(w, "database error", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(j)
	})
	submit := func(w http.ResponseWriter, r *http.Request, syncMode bool) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", 405)
			return
		}
		ctx := otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header))
		ctx, span := otel.Tracer("ml-api").Start(ctx, "http.submit_job")
		defer span.End()
		var req struct {
			Limit int `json:"limit"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil || req.Limit < 1 || req.Limit > 5000 {
			received.WithLabelValues("invalid").Inc()
			http.Error(w, "limit must be between 1 and 5000", 400)
			return
		}
		token := make([]byte, 16)
		if _, err := rand.Read(token); err != nil {
			http.Error(w, "random error", 500)
			return
		}
		id := "job-" + hex.EncodeToString(token)
		span.SetAttributes(attribute.String("job.id", id), attribute.Int("job.limit", req.Limit))
		dbctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := store.Create(dbctx, db, id, req.Limit)
		cancel()
		if err != nil {
			received.WithLabelValues("db_error").Inc()
			http.Error(w, "database error", 503)
			return
		}
		payload, _ := json.Marshal(app.Request{JobID: id, Limit: req.Limit})
		c, cancel := context.WithTimeout(ctx, 15*time.Second)
		err = producer.WriteMessages(c, kafka.Message{Key: []byte(id), Value: payload, Headers: telemetry.InjectKafka(ctx)})
		cancel()
		if err != nil {
			received.WithLabelValues("kafka_error").Inc()
			failCtx, failCancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = store.Fail(failCtx, db, id, "error publishing to Kafka")
			failCancel()
			slog.Error("kafka.publish.failed", "job_id", id, "error", err)
			http.Error(w, "queue unavailable", 503)
			return
		}
		received.WithLabelValues("queued").Inc()
		slog.Info("job.queued", "job_id", id, "limit", req.Limit, "trace_id", telemetry.ID(ctx))
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Location", "/jobs/"+id)
		if !syncMode {
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{"job_id": id, "status": "queued"})
			return
		}
		// Compatibilidad: la ruta síncrona espera el mismo trabajo Kafka+gRPC; no implementa otro flujo.
		waitCtx, waitCancel := context.WithTimeout(ctx, 90*time.Second)
		defer waitCancel()
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		for {
			j, getErr := store.Get(waitCtx, db, id)
			if getErr == nil && (j.Status == "completed" || j.Status == "failed") {
				if j.Status == "failed" {
					http.Error(w, fmt.Sprintf("job failed: %s", j.Error), 502)
					return
				}
				_ = json.NewEncoder(w).Encode(j)
				return
			}
			select {
			case <-ticker.C:
			case <-waitCtx.Done():
				w.WriteHeader(http.StatusAccepted)
				_ = json.NewEncoder(w).Encode(map[string]any{"job_id": id, "status": "processing"})
				return
			}
		}
	}
	mux.HandleFunc("/predict-batch-async", func(w http.ResponseWriter, r *http.Request) { submit(w, r, false) })
	mux.HandleFunc("/predict-batch", func(w http.ResponseWriter, r *http.Request) { submit(w, r, true) })

	mux.Handle("/", http.FileServer(http.Dir("./frontend")))

	srv := &http.Server{Addr: ":9000", Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(c)
	}()
	slog.Info("api.started", "port", 9000)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		panic(err)
	}
}
