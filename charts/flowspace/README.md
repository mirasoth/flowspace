# flowspace Helm chart

Kubernetes deployment for [flowspace](../..). It deploys:

- **flowspace server** — built from the repo-root `Dockerfile` (`EXPOSE 8620`)
- **PostgreSQL with pgvector** — `pgvector/pgvector:pg16` (StatefulSet + PVC)
- **MinIO** — S3-compatible object storage (StatefulSet + PVC)
- **Bucket creation** — an init container on the server pod

## Install

Build and push the server image first (the chart does not build it):

```bash
docker build -t <registry>/flowspace-server:0.1.0 .
docker push <registry>/flowspace-server:0.1.0
```

Then install with your image and production credentials:

```bash
helm install flowspace ./charts/flowspace \
  --namespace flowspace --create-namespace \
  --set image.repository=<registry>/flowspace-server \
  --set postgresql.auth.password=<strong-password> \
  --set minio.auth.rootPassword=<strong-password> \
  --set config.acpAgentUrl=ws://flowjet:8618/acp
```

Expose the API (optional):

```bash
helm upgrade flowspace ./charts/flowspace \
  --set ingress.enabled=true \
  --set ingress.hosts[0].host=flowspace.example.com \
  --set ingress.hosts[0].paths[0].path=/ \
  --set ingress.hosts[0].paths[0].pathType=Prefix
```

## Using external services

Disable the bundled dependencies and point at managed services:

```bash
helm install flowspace ./charts/flowspace \
  --set postgresql.enabled=false \
  --set externalDatabase.dsn="postgres://user:pass@db.example.com:5432/flowspace?sslmode=require" \
  --set minio.enabled=false \
  --set externalS3.endpoint=s3.example.com:443 \
  --set externalS3.accessKey=... \
  --set externalS3.secretKey=... \
  --set externalS3.bucket=flowspace
```

You can also supply all credentials from a pre-created Secret (must contain
keys `dsn`, `s3AccessKey`, `s3SecretKey`, `embeddingApiKey`):

```bash
--set existingSecret=my-flowspace-secret
```

## Why bucket creation is an init container

The server calls `objectstore.BucketExists` at startup and exits fatally when
the bucket is missing. A Helm post-install hook Job would run *after* the
server pods start, causing a crash-loop on a fresh install. Running bucket
creation as an init container guarantees the bucket exists before the server
process starts. Disable it with
`--set minio.createBucket.enabled=false` if you pre-provision the bucket.

## Key values

| Value | Default | Description |
|---|---|---|
| `image.repository` | `flowspace-server` | Server image |
| `image.tag` | `.Chart.AppVersion` | Server image tag |
| `service.port` | `8620` | HTTP port |
| `config.acpAgentUrl` | `ws://flowjet:8618/acp` | flowjet ACP endpoint |
| `config.enableWeb` | `false` | Builtin web dashboard |
| `postgresql.enabled` | `true` | Bundle pgvector Postgres |
| `minio.enabled` | `true` | Bundle MinIO |
| `minio.createBucket.enabled` | `true` | Create bucket via init container |
| `ingress.enabled` | `false` | Expose via Ingress |
| `autoscaling.enabled` | `false` | HPA for the server |

See [values.yaml](values.yaml) for the full list. All `FLOWSPACE_*` settings are
under `config`; use `extraEnv` for anything not exposed.

## Validate

```bash
helm lint ./charts/flowspace
helm template flowspace ./charts/flowspace
```
