# Cómo integrar este paquete

Paquete preparado tomando como referencia la versión pública de `main` consultada el 20 de octubre de 2026. **No contiene el proyecto completo**, sino archivos nuevos y reemplazos de archivos concretos. No se modificó el repositorio remoto.

1. En Kali Linux, entra en la carpeta del repositorio actual. Si tu rama tiene cambios locales, haz `git status` y crea primero un commit/copia de seguridad.
2. Descomprime el ZIP en una carpeta *temporal*. Copia **el contenido** de `grpc_implementation/` a la **raíz de tu repositorio**, respetando las rutas. Se reemplazan `main.go`, `controllers/prediction.go`, `Dockerfile`, `docker-compose.yml`, `go.mod`, `coordinator/go.mod`, `coordinator/Dockerfile`, `coordinator/balancer/backend.go`, `batch.go`, `health.go` y `README.md`; se agregan `proto/`, `grpcservice/`, `scripts/` y tests. `coordinator/main.go`, controladores HTTP, PostgreSQL, Nginx y `ml/` permanecen como estaban.
3. Revisa `git diff`, especialmente si añadiste integración Consul en archivos que aún no has publicado. Este paquete preserva HTTP :8080/heartbeat pero toma como base el `main.go` del worker publicado, que no llamaba a `consul.Maintain`.
4. Ejecuta `docker compose up --build -d`, y comprueba `docker compose logs --tail=80 coordinator worker-1 worker-2 worker-3`.
5. Instala `grpcurl` y ejecuta las pruebas indicadas en README; **agrega al README las respuestas reales** que obtengas.

## Importante sobre módulos y dependencias

Los archivos `.pb.go` no están incluidos para evitar mantener código autogenerado a mano. Los dos Dockerfiles **generan automáticamente** esos archivos durante el build y ejecutan `go mod tidy` antes de compilar. Para trabajar con `go test` desde el host ejecuta los comandos de generación del README.

Se necesita acceso a Internet durante la primera construcción para descargar los módulos Go, herramientas `protoc` y dependencias de Python. Este paquete pudo validar sintaxis Protobuf y formato Go, pero no descargar dependencias ni levantar contenedores en el entorno de preparación.

## Si prefieres aplicar con terminal

```bash
# Asegúrate de estar en la carpeta original del repositorio.
cp -a /ruta/al/grpc_implementation/. ./

git status
docker compose up --build -d
```
