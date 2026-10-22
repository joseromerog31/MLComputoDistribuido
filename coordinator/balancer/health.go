package balancer

import (
	"context"
	"log"
	"sync"
	"time"

	"worker/pb"
)

func (lb *LoadBalancer) checkBackend(backend *Backend) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	response, err := backend.Client.Health(ctx, &pb.HealthRequest{})
	alive := err == nil && response != nil && response.GetStatus() == "ok"

	previous := backend.IsAlive()
	backend.SetAlive(alive)
	if previous != alive {
		if alive {
			log.Printf("[GRPC HEALTH] %s disponible", backend.Name)
		} else {
			log.Printf("[GRPC HEALTH] %s dejo de responder: %v", backend.Name, err)
		}
	}
}

func (lb *LoadBalancer) checkAllBackends() {
	var wg sync.WaitGroup
	for _, backend := range lb.Backends {
		wg.Add(1)
		go func(b *Backend) {
			defer wg.Done()
			lb.checkBackend(b)
		}(backend)
	}
	wg.Wait()
}

func (lb *LoadBalancer) StartHealthChecks(interval time.Duration) {
	go func() {
		lb.checkAllBackends()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			lb.checkAllBackends()
		}
	}()
}
