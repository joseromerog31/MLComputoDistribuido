## Objetivo y características

El proyecto tiene como objetivo distribuir la inferencia de un modelo de regresión de Machine Learning entre múltiples instancias de un servicio, utilizando registros de partidos de la Liga MX almacenados en PostgreSQL.

El sistema implementa una arquitectura de microservicios desplegada en Kubernetes, incorporando comunicación mediante gRPC, mensajería asíncrona mediante Kafka, seguridad mediante mTLS y herramientas de observabilidad.

## Estructura del proyecto

```text
MLComputoDistribuido/
├── cmd/
│   ├── api/
│   │   └── main.go               # Arranque de la API HTTP y frontend
│   ├── coordinator/
│   │   └── main.go               # Coordinación y distribución de tareas
│   └── worker/
│       └── main.go               # Arranque del servicio de inferencia
├── controllers/                  # Lógica de procesamiento de predicciones
├── coordinator/
│   ├── balancer/                 # Distribución de lotes entre workers
│   ├── controllers/              # Gestión de solicitudes de procesamiento
│   ├── discovery/                # Descubrimiento de workers en Kubernetes
│   ├── kafkamq/                  # Producción y gestión de mensajes Kafka
│   ├── models/                   # Consultas y persistencia en PostgreSQL
│   └── routes/                   # Definición de rutas HTTP
├── data/                         # Datos de entrada de la Liga MX
├── database/                     # Inicialización y configuración de PostgreSQL
├── frontend/                     # Interfaz HTML, CSS y JavaScript
├── grpcservice/                  # Implementación de servicios y clientes gRPC
├── kafkamq/                      # Procesamiento de mensajes Kafka
├── k8s/                          # Manifiestos y configuración de Kubernetes
│   ├── apps.yaml                 # Microservicios, deployments y services
│   └── kafka.yaml                # Configuración del clúster Kafka
├── ml/                           # Modelo de regresión y scripts de Python
├── pb/                           # Código Go generado desde Protobuf
├── proto/
│   └── prediction.proto          # Contrato de comunicación gRPC
├── scripts/
│   ├── create-secrets.sh         # Generación de secretos y certificados
│   ├── deploy.sh                 # Construcción de imágenes y despliegue
│   ├── generate-proto.sh         # Generación de código gRPC y Protobuf
│   ├── smoke-test.sh             # Prueba de integración del sistema
│   ├── test-fault-tolerance.sh   # Pruebas de tolerancia a fallos
│   └── test-mtls-grpc.sh         # Pruebas de seguridad y comunicación gRPC
├── Dockerfile                    # Construcción de imágenes de microservicios
└── README.md                     # Documentación del proyecto
```

## Requisitos

- Docker.
- Minikube.
- Kubernetes CLI (kubectl).
- Go.
- Una máquina con mínimo 16 GB de RAM y aprox. 30 GB libres de espacio

## Instalación y ejecución

### 1. Clonar el repositorio

```bash
git clone https://github.com/joseromerog31/MLComputoDistribuido.git
cd MLComputoDistribuido
```

### 2. Crear el cluster de minikube

```bash
minikube start --driver=docker --cpus=4 --memory=8192 --disk-size=20g
```

Para ver que kubernetes está activo:

```bash
minikube status
kubectl get nodes
```

### 3. Desplegar el proyecto

```bash
bash scripts/deploy.sh
```

Si ya se había creado el cluster:

```bash
minikube start
bash cluster/scripts/deploy.sh
```

### 4. Acceso al sistema

En una terminal independiente ejecutar:

```bash
kubectl -n ml port-forward svc/ml-api 8080:9000
```

Y en otra:

```bash
kubectl -n ml port-forward svc/grafana 3000:3000
```

### 5. Construcción de imágenes y despliegue del proyecto en Kubernetes.

```bash
deploy.sh
```

### 6. Creación de los secretos utilizados por el sistema.

```bash
create-secrets.sh
```

### 7. REcuperar la contraseña de Grafana.

```bash
kubectl get secret grafana -n ml -o jsonpath='{.data.admin-password}' | base64 -d; echo
```

### 8. Smoke test

```bash
bash scripts/smoke-test.sh
```
Verifica: 
_ Disponibilidad de la API mediante /health.
- Creación de trabajos asíncronos.
- Procesamiento de mensajes mediante Kafka.
- Comunicación entre servicios mediante gRPC.
- Consulta de registros en PostgreSQL.
- Distribución de registros entre los workers.
- Obtención de las predicciones.
- Finalización del trabajo con estado completed.

### 9. Tolerancia a fallos

```bash
bash scripts/test-fault-tolerance.sh
```
Esta prueba verifica que el sistema puede continuar operando ante la pérdida de instancias del servicio Worker.

### 10. Seguridad mTLS y comunicación gRPC

```bash
bash scripts/test-fault-tolerance.sh
```
Esta prueba verifica la comunicación segura entre servicios mediante gRPC y la autenticación mutua mediante certificados digitales.

### 11. Detener los contenedores

```bash
minikube stop
```