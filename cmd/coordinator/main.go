package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"sync"
	"syscall"
	"time"

	"mlcluster/internal/app"
	"mlcluster/internal/security"
	"mlcluster/internal/store"
	"mlcluster/internal/telemetry"
	"worker/pb"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

var completed = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "ml_jobs_processed_total", Help: "Processed jobs"}, []string{"status"})
var grpcCalls = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "ml_grpc_calls_total", Help: "Coordinator gRPC calls"}, []string{"outcome"})
var duration = prometheus.NewHistogram(prometheus.HistogramOpts{Name: "ml_job_duration_seconds", Help: "Job execution seconds", Buckets: prometheus.DefBuckets})

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	shutdown, err := telemetry.Init(ctx, "ml-coordinator")
	if err != nil {
		panic(err)
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = shutdown(c)
	}()
	prometheus.MustRegister(completed, grpcCalls, duration)
	db, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		panic(err)
	}
	defer db.Close()
	if err = db.Ping(ctx); err != nil {
		panic(err)
	}
	if err = store.Init(ctx, db); err != nil {
		panic(err)
	}
	creds, err := security.ClientCredentials()
	if err != nil {
		panic(err)
	}
	srv := &http.Server{Addr: ":9090", Handler: httpMux()}
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("metrics.server.error", "error", err)
		}
	}()
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(c)
	}()
	// Recreate consumer after a transient failure so uncommitted messages can be re-delivered.
	for ctx.Err() == nil {
		reader := kafka.NewReader(kafka.ReaderConfig{Brokers: app.Brokers(), GroupID: "ml-coordinators", Topic: app.Topic, MinBytes: 1, MaxBytes: 10e6, CommitInterval: 0})
		slog.Info("kafka.consumer.ready", "topic", app.Topic, "group", "ml-coordinators")
		for ctx.Err() == nil {
			msg, fetchErr := reader.FetchMessage(ctx)
			if fetchErr != nil {
				slog.Error("kafka.fetch.failed", "error", fetchErr)
				break
			}
			workCtx, span := otel.Tracer("ml-coordinator").Start(telemetry.ExtractKafka(ctx, msg.Headers), "kafka.process_job")
			var req app.Request
			err := json.Unmarshal(msg.Value, &req)
			if err == nil {
				span.SetAttributes(attribute.String("job.id", req.JobID))
				err = handle(workCtx, db, creds, req)
			}
			span.End()
			if err != nil {
				// Active leases and database outages are not acknowledged; restart reader to retry.
				slog.Error("kafka.process.failed", "job_id", req.JobID, "error", err)
				break
			}
			if err := reader.CommitMessages(ctx, msg); err != nil {
				slog.Error("kafka.commit.failed", "error", err)
				break
			}
		}
		_ = reader.Close()
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
	}
}
func httpMux() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.Handler())
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200); _, _ = w.Write([]byte("ok")) })
	return mux
}
func handle(parent context.Context, db *pgxpool.Pool, creds credentials.TransportCredentials, req app.Request) error {
	if req.JobID == "" || req.Limit < 1 || req.Limit > 5000 {
		return fmt.Errorf("kafka message inválido")
	}
	ctx, cancel := context.WithTimeout(parent, 150*time.Second)
	defer cancel()
	acquired, err := store.Claim(ctx, db, req.JobID)
	if errors.Is(err, store.ErrFinished) {
		return nil
	}
	if err != nil {
		return err
	}
	if !acquired {
		return nil
	}
	begin := time.Now()
	records, err := fetchRecords(ctx, db, req.Limit)
	if err == nil && len(records) == 0 {
		err = fmt.Errorf("no hay partidos disponibles en ml_features")
	}
	var dist []store.Distribution
	var predictions []store.Prediction
	if err == nil {
		dist, predictions, err = dispatch(ctx, creds, records)
	}
	if err != nil {
		completed.WithLabelValues("failed").Inc()
		slog.Error("job.failed", "job_id", req.JobID, "error", err, "trace_id", telemetry.ID(parent))
		return store.Fail(ctx, db, req.JobID, err.Error())
	}
	if err := store.Complete(ctx, db, req.JobID, dist, predictions, len(records)); err != nil {
		return err
	}
	completed.WithLabelValues("completed").Inc()
	duration.Observe(time.Since(begin).Seconds())
	slog.Info("job.completed", "job_id", req.JobID, "rows", len(records), "workers", len(dist), "trace_id", telemetry.ID(parent))
	return nil
}

type feature struct {
	id    int64
	value float64
}

func fetchRecords(ctx context.Context, db *pgxpool.Pool, limit int) ([]feature, error) {
	rows, err := db.Query(ctx, `SELECT id,home_avg_goals_last5 FROM ml_features WHERE home_avg_goals_last5 IS NOT NULL ORDER BY date,id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []feature
	for rows.Next() {
		var r feature
		if err := rows.Scan(&r.id, &r.value); err != nil {
			return nil, err
		}
		result = append(result, r)
	}
	return result, rows.Err()
}

func dispatch(ctx context.Context, creds credentials.TransportCredentials, features []feature) ([]store.Distribution, []store.Prediction, error) {
	// Headless Service devuelve únicamente los Pod IPs Ready. Nunca persistir esas IPs.
	ips, err := net.LookupHost("ml-worker-headless.ml.svc.cluster.local")
	if err != nil {
		return nil, nil, fmt.Errorf("kubernetes DNS worker: %w", err)
	}
	unique := map[string]bool{}
	addresses := []string{}
	for _, ip := range ips {
		if !unique[ip] {
			unique[ip] = true
			addresses = append(addresses, ip)
		}
	}
	sort.Strings(addresses)
	if len(addresses) == 0 {
		return nil, nil, fmt.Errorf("sin workers Ready")
	}
	if len(addresses) > 3 {
		addresses = addresses[:3]
	}
	if len(addresses) > len(features) {
		addresses = addresses[:len(features)]
	}
	type out struct {
		i      int
		worker string
		values []store.Prediction
		err    error
	}
	results := make(chan out, len(addresses))
	var wg sync.WaitGroup
	for i, ip := range addresses {
		start, end := i*len(features)/len(addresses), (i+1)*len(features)/len(addresses)
		batch := make([]*pb.PredictionRecord, 0, end-start)
		for _, f := range features[start:end] {
			batch = append(batch, &pb.PredictionRecord{Id: f.id, HomeAvgGoalsLast5: f.value})
		}
		wg.Add(1)
		go func(i int, ip string, chunk []*pb.PredictionRecord) {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
			conn, err := grpc.NewClient(net.JoinHostPort(ip, "50051"), grpc.WithTransportCredentials(creds))
			if err != nil {
				results <- out{i: i, err: err}
				return
			}
			defer conn.Close()
			cctx, span := otel.Tracer("ml-coordinator").Start(cctx, "grpc.predict.worker")
			defer span.End()
			// Actualizar metadata con el nuevo span activo.
			cctx = telemetry.GRPCOutgoing(cctx)
			response, err := pb.NewPredictionServiceClient(conn).PredictBatch(cctx, &pb.BatchRequest{Records: chunk}, grpc.WaitForReady(true))
			if err != nil {
				grpcCalls.WithLabelValues("error").Inc()
				results <- out{i: i, err: err}
				return
			}
			grpcCalls.WithLabelValues("ok").Inc()
			values := make([]store.Prediction, 0, len(response.Predictions))
			for _, p := range response.Predictions {
				values = append(values, store.Prediction{ID: p.GetId(), Prediction: p.GetPrediction()})
			}
			if len(values) != len(chunk) {
				results <- out{i: i, err: fmt.Errorf("worker %s devolvió %d registros, esperados %d", response.GetWorker(), len(values), len(chunk))}
				return
			}
			results <- out{i: i, worker: response.GetWorker(), values: values}
		}(i, ip, batch)
	}
	wg.Wait()
	close(results)
	byIndex := make([]out, len(addresses))
	for r := range results {
		byIndex[r.i] = r
	}
	dist := make([]store.Distribution, 0, len(addresses))
	predictions := []store.Prediction{}
	for _, r := range byIndex {
		if r.err != nil {
			return nil, nil, r.err
		}
		dist = append(dist, store.Distribution{Worker: r.worker, Processed: len(r.values)})
		predictions = append(predictions, r.values...)
	}
	return dist, predictions, nil
}
