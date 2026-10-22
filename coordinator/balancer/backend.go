package balancer

import (
	"fmt"
	"net"
	"net/url"
	"sync"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"worker/pb"
)

const workerGRPCPort = "50051"

type Backend struct {
	Name string
	URL  *url.URL // La configuracion BACKEND_URLS existente sigue siendo valida.

	Conn   *grpc.ClientConn
	Client pb.PredictionServiceClient

	mu    sync.RWMutex
	Alive bool
}

func NewBackend(name string, target string) (*Backend, error) {
	backendURL, err := url.Parse(target)
	if err != nil {
		return nil, err
	}
	if backendURL.Hostname() == "" {
		return nil, fmt.Errorf("worker %s tiene URL invalida: %q", name, target)
	}
	address := net.JoinHostPort(backendURL.Hostname(), workerGRPCPort)

	// El canal se reutiliza para los RPC de salud y prediccion.
	// Sin TLS solo dentro de la red privada de Docker.
	conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("creando cliente gRPC %s: %w", name, err)
	}
	return &Backend{
		Name: name, URL: backendURL, Conn: conn,
		Client: pb.NewPredictionServiceClient(conn), Alive: false,
	}, nil
}

func (b *Backend) IsAlive() bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.Alive
}

func (b *Backend) SetAlive(alive bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.Alive = alive
}
