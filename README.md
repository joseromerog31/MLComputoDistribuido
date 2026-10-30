## Objetivo y características

El objetivo es distribuir la inferencia de un modelo de regresión entre varias instancias de un servicio, en lugar de ejecutar todo el lote en un único proceso.

- Consultar registros y características (`home_avg_goals_last5`) desde PostgreSQL.
- Dividir un lote entre los workers disponibles.
- Ejecutar las predicciones en Python y devolver los resultados como JSON.
- Descubrir workers registrados como `ml-worker` mediante Consul.
- Incorporar gRPC y Protocol Buffers para la comunicación interna entre coordinador y workers.
- Incorporar Kafka para procesar tareas de manera asíncrona y consultar posteriormente su estado.
- Presentar resultados, distribución por worker e historial local en una interfaz web opcional.

## Tecnologías

- **Go:** API HTTP, coordinador, workers, descubrimiento, clientes gRPC y mensajería.
- **Python 3.12:** inferencia del modelo ML.
- **PostgreSQL 12:**
- **Docker y Docker Compose:** construcción y despliegue de servicios.
- **Nginx:** reverse proxy y alojamiento del frontend.
- **Consul 1.22.7:** registro y descubrimiento de instancias saludables.
- **gRPC y Protocol Buffers:**
- **Apache Kafka 3.8.0:** broker de mensajes y tópicos para trabajo asíncrono.
- **HTML, CSS y JavaScript:** UI.

## Estructura del proyecto

```text
MLComputoDistribuido/
├── consul/                       # Registro/mantenimiento de los workers
├── controllers/                  # Lógica HTTP del worker
├── coordinator/
│   ├── balancer/                 # Distribución de lotes, clientes gRPC y health
│   ├── controllers/              # Endpoints de procesamiento síncrono/asíncrono
│   ├── discovery/                # Consulta a Consul
│   ├── kafkamq/                  # Comunicación con Kafka
│   ├── models/                   # Consulta de características a PostgreSQL
│   ├── routes/                   # Rutas HTTP del coordinador
│   └── main.go
├── data/                         # Datos de entrada de la Liga MX
├── database/                     # Scripts SQL de inicialización e importación
├── frontend/                     # Interfaz HTML/CSS/JavaScript
├── grpcservice/                  # Implementación relacionada con gRPC
├── kafkamq/                      # Consumo de tareas Kafka en workers
├── ml/                           # Modelo y scripts de Python
├── nginx/                        # Configuraciones del proxy
├── pb/                           # Código Go generado desde Protobuf
├── proto/prediction.proto        # Contrato del servicio gRPC
├── routes/                       # Rutas HTTP del worker
├── scripts/                      # Scripts de apoyo/pruebas
├── main.go                       # Arranque de un worker
├── docker-compose.yml            # Servicios base
├── docker-compose.frontend.yml   # Activación de la interfaz
├── docker-compose.kafka.yml      # Broker, tópicos y configuración Kafka
├── Dockerfile                    # Imagen de worker
└── README.md
```

## Requisitos

- Docker Engine y el complemento **Docker Compose** (`docker compose`).
- Git para clonar el repositorio.
- `curl` para las pruebas HTTP.
- `grpcurl` únicamente si se van a comprobar los endpoints gRPC directamente.
- Un navegador para la interfaz y la consola del Consul.

## Instalación y ejecución

### 1. Clonar el repositorio

```bash
git clone https://github.com/joseromerog31/MLComputoDistribuido.git
cd MLComputoDistribuido
```

### 2. Iniciar los servicios

```bash
docker compose \
  -f docker-compose.yml \
  -f docker-compose.frontend.yml \
  -f docker-compose.kafka.yml \
  up --build -d
```

Para seguir los logs:

```bash
docker compose logs --tail=100 coordinator worker-1 worker-2 worker-3
docker compose logs --tail=100 consul
```

### 3. Verificar que el sistema responde


```bash
curl -i http://localhost:8080/health
```

### 4. Detener los contenedores

Usa la misma combinación de archivos Compose con la que iniciaste el sistema. Por ejemplo, para la configuración completa:

```bash
docker compose \
  -f docker-compose.yml \
  -f docker-compose.frontend.yml \
  -f docker-compose.kafka.yml \
  down
```

## Endpoints HTTP

### Rutas del coordinador

| Método | Ruta del coordinador | Uso | Estado |
|---|---|---|---|
| `GET` | `/health` | Comprobar respuesta del coordinador. | Publicado. |
| `POST` | `/predict-batch` | Ejecutar un lote síncrono. | Publicado; depende de gRPC operativo. |
| `POST` | `/predict-batch-async` | Encolar un lote y obtener un `job_id`. | Requiere la integración local del controlador asíncrono. |
| `GET` | `/jobs/{id}` | Consultar un trabajo asíncrono. | Requiere la integración local del controlador asíncrono. |

### Frontend

```bash
http://localhost:8080/
```

### Consul

```bash
http://localhost:8500/ui/dc1/services
```

## Pruebas de gRPC y Protobuf

El contrato se encuentra en `proto/prediction.proto`. Declara el servicio `prediction.v1.PredictionService` y dos métodos:

| RPC | Propósito |
|---|---|
| `Health(HealthRequest)` | Comprobar el estado de un worker por gRPC. |
| `PredictBatch(BatchRequest)` | Enviar registros para obtener predicciones. |

Las pruebas usan `-proto` para leer el contrato; **no necesitan un archivo `prediction.protoset`** ni dependen de que el servidor tenga habilitada la reflexión gRPC.

### Verificar salud de un worker

```bash
grpcurl -plaintext \
  -import-path proto \
  -proto prediction.proto \
  -d '{}' \
  localhost:50051 \
  prediction.v1.PredictionService/Health
```

### Ejecutar una inferencia gRPC

```bash
grpcurl -plaintext \
  -import-path proto \
  -proto prediction.proto \
  -d '{"records":[{"id":"1","homeAvgGoalsLast5":1.2},{"id":"2","homeAvgGoalsLast5":2.1}]}' \
  localhost:50051 \
  prediction.v1.PredictionService/PredictBatch
```

## Mensajería asíncrona con Kafka

La configuración `docker-compose.kafka.yml` agrega un broker Kafka y un contenedor de inicialización. Se definen **tres tópicos, con tres particiones cada uno**:

| Tópico | Uso |
|---|---|
| `ml.predictions.requests` | Publicación de tareas para los workers. |
| `ml.predictions.results` | Publicación de resultados. |
| `ml.predictions.errors` | Publicación de errores de procesamiento. |

### Verificar los tópicos

```bash
docker compose -f docker-compose.yml -f docker-compose.kafka.yml \
  exec kafka /opt/kafka/bin/kafka-topics.sh \
  --bootstrap-server kafka:9092 --list
```

Para revisar registros:

```bash
docker compose -f docker-compose.yml -f docker-compose.kafka.yml \
  logs --tail=100 kafka kafka-init worker-1 worker-2 worker-3 coordinator
```

## Consul y tolerancia a fallos

### Prueba de tolerancia a fallos

Con el sistema iniciado, detener un worker:

```bash
docker compose stop worker-2
```

Restaurar el worker:

```bash
docker compose start worker-2
```