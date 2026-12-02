package security

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"

	"google.golang.org/grpc/credentials"
)

// TLS es obligatorio: sin certificados válidos el servicio no arranca.
func CA(path string) (*x509.CertPool, error) {
	pem, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("CA PEM inválido: %s", path)
	}
	return pool, nil
}

func ServerCredentials() (credentials.TransportCredentials, error) {
	cert, err := tls.LoadX509KeyPair("/tls/tls.crt", "/tls/tls.key")
	if err != nil {
		return nil, err
	}
	pool, err := CA("/tls/ca.crt")
	if err != nil {
		return nil, err
	}
	cfg := &tls.Config{
		MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert},
		ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return fmt.Errorf("sin certificado cliente")
			}
			for _, name := range cs.PeerCertificates[0].DNSNames {
				if name == "ml-coordinator.ml.svc.cluster.local" {
					return nil
				}
			}
			return fmt.Errorf("identidad cliente no autorizada")
		},
	}
	return credentials.NewTLS(cfg), nil
}

func ClientCredentials() (credentials.TransportCredentials, error) {
	cert, err := tls.LoadX509KeyPair("/tls/tls.crt", "/tls/tls.key")
	if err != nil {
		return nil, err
	}
	pool, err := CA("/tls/ca.crt")
	if err != nil {
		return nil, err
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}, RootCAs: pool,
		ServerName: "ml-worker-headless.ml.svc.cluster.local"}
	return credentials.NewTLS(cfg), nil
}
