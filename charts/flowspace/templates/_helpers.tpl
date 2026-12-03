{{/* Expand the name of the chart. */}}
{{- define "flowspace.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* Fully qualified app name. */}}
{{- define "flowspace.fullname" -}}
{{- if .Values.fullnameOverride -}}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- $name := default .Chart.Name .Values.nameOverride -}}
{{- if contains $name .Release.Name -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/* Chart label. */}}
{{- define "flowspace.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* Common labels. */}}
{{- define "flowspace.labels" -}}
helm.sh/chart: {{ include "flowspace.chart" . }}
{{ include "flowspace.selectorLabels" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{/* Selector labels. */}}
{{- define "flowspace.selectorLabels" -}}
app.kubernetes.io/name: {{ include "flowspace.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{/* Component-scoped labels/selectors. */}}
{{- define "flowspace.componentLabels" -}}
{{ include "flowspace.labels" . }}
app.kubernetes.io/component: {{ .component }}
{{- end -}}

{{- define "flowspace.componentSelectorLabels" -}}
{{ include "flowspace.selectorLabels" . }}
app.kubernetes.io/component: {{ .component }}
{{- end -}}

{{/* ServiceAccount name. */}}
{{- define "flowspace.serviceAccountName" -}}
{{- if .Values.serviceAccount.create -}}
{{- default (include "flowspace.fullname" .) .Values.serviceAccount.name -}}
{{- else -}}
{{- default "default" .Values.serviceAccount.name -}}
{{- end -}}
{{- end -}}

{{/* Server image reference. */}}
{{- define "flowspace.image" -}}
{{- $tag := default .Chart.AppVersion .Values.image.tag -}}
{{- printf "%s:%s" .Values.image.repository $tag -}}
{{- end -}}

{{/* PostgreSQL component name. */}}
{{- define "flowspace.postgresql.fullname" -}}
{{- printf "%s-postgresql" (include "flowspace.fullname" .) | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* MinIO component name. */}}
{{- define "flowspace.minio.fullname" -}}
{{- printf "%s-minio" (include "flowspace.fullname" .) | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* flowjet (ACP execution plane) component name. */}}
{{- define "flowspace.flowjet.fullname" -}}
{{- printf "%s-flowjet" (include "flowspace.fullname" .) | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* web (reference UI) component name. */}}
{{- define "flowspace.web.fullname" -}}
{{- printf "%s-web" (include "flowspace.fullname" .) | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* Secret name holding flowjet credentials (LLM provider keys). */}}
{{- define "flowspace.flowjet.secretName" -}}
{{- if .Values.flowjet.existingSecret -}}
{{- .Values.flowjet.existingSecret -}}
{{- else -}}
{{- printf "%s-flowjet-secret" (include "flowspace.fullname" .) -}}
{{- end -}}
{{- end -}}

{{/*
Resolve the flowspace ACP agent URL.
Bundled flowjet: ws://<flowjet-service>:8618/acp
External:        config.acpAgentUrl as-is (operator points at their own agent).
*/}}
{{- define "flowspace.acpAgentUrl" -}}
{{- if .Values.flowjet.enabled -}}
{{- printf "ws://%s:%v/acp" (include "flowspace.flowjet.fullname" .) .Values.flowjet.service.port -}}
{{- else -}}
{{- .Values.config.acpAgentUrl -}}
{{- end -}}
{{- end -}}

{{/*
Resolve the S3 endpoint URL used by flowjet's workspace sync (s3fs).
Bundled MinIO: http://<minio-service>:<apiPort>
External:      externalS3.endpoint, with http/https chosen from tlsEnabled.
*/}}
{{- define "flowspace.syncEndpointUrl" -}}
{{- if .Values.minio.enabled -}}
{{- printf "http://%s:%v" (include "flowspace.minio.fullname" .) .Values.minio.service.apiPort -}}
{{- else -}}
{{- $scheme := ternary "https" "http" .Values.externalS3.tlsEnabled -}}
{{- printf "%s://%s" $scheme .Values.externalS3.endpoint -}}
{{- end -}}
{{- end -}}

{{/* S3 bucket used as the shared workspace tree (flowspace writes, flowjet syncs). */}}
{{- define "flowspace.syncBucket" -}}
{{- include "flowspace.s3Bucket" . -}}
{{- end -}}

{{/* Secret name holding flowspace credentials. */}}
{{- define "flowspace.secretName" -}}
{{- if .Values.existingSecret -}}
{{- .Values.existingSecret -}}
{{- else -}}
{{- printf "%s-secret" (include "flowspace.fullname" .) -}}
{{- end -}}
{{- end -}}

{{/*
Resolve the PostgreSQL DSN.
Bundled:   postgres://<user>:<pass>@<pg-service>:5432/<db>?sslmode=disable
External:  externalDatabase.dsn if set, otherwise assembled from host/port/...
*/}}
{{- define "flowspace.databaseDSN" -}}
{{- if .Values.postgresql.enabled -}}
{{- $a := .Values.postgresql.auth -}}
{{- printf "postgres://%s:%s@%s:%v/%s?sslmode=disable" $a.username $a.password (include "flowspace.postgresql.fullname" .) .Values.postgresql.service.port $a.database -}}
{{- else if .Values.externalDatabase.dsn -}}
{{- .Values.externalDatabase.dsn -}}
{{- else -}}
{{- $e := .Values.externalDatabase -}}
{{- printf "postgres://%s:%s@%s:%v/%s?sslmode=%s" $e.user $e.password $e.host $e.port $e.database $e.sslmode -}}
{{- end -}}
{{- end -}}

{{/*
PostgreSQL base DSN for the flowjet/soothe agent state. Soothe appends
"/<database>" from postgres_databases to this value, so it MUST NOT contain a
database path or a query string. TLS mode for an external server can be set
with PGSSLMODE in flowjet.extraEnv.
*/}}
{{- define "flowspace.soothePostgresBaseDSN" -}}
{{- $state := .Values.flowjet.state -}}
{{- if $state.postgresBaseDsn -}}
{{- $state.postgresBaseDsn -}}
{{- else if .Values.postgresql.enabled -}}
{{- $a := .Values.postgresql.auth -}}
{{- printf "postgresql://%s:%s@%s:%v" $a.username $a.password (include "flowspace.postgresql.fullname" .) .Values.postgresql.service.port -}}
{{- else if .Values.externalDatabase.dsn -}}
{{- $u := urlParse .Values.externalDatabase.dsn -}}
{{- $userinfo := "" -}}
{{- if $u.userinfo -}}{{- $userinfo = printf "%s@" $u.userinfo -}}{{- end -}}
{{- printf "%s://%s%s" $u.scheme $userinfo $u.host -}}
{{- else -}}
{{- $e := .Values.externalDatabase -}}
{{- $userinfo := "" -}}
{{- if $e.user -}}{{- $userinfo = printf "%s:%s@" $e.user $e.password -}}{{- end -}}
{{- printf "postgresql://%s%s:%v" $userinfo $e.host $e.port -}}
{{- end -}}
{{- end -}}

{{/* Resolve S3 endpoint / credentials / bucket. */}}
{{- define "flowspace.s3Endpoint" -}}
{{- if .Values.minio.enabled -}}
{{- printf "%s:%v" (include "flowspace.minio.fullname" .) .Values.minio.service.apiPort -}}
{{- else -}}
{{- .Values.externalS3.endpoint -}}
{{- end -}}
{{- end -}}

{{- define "flowspace.s3AccessKey" -}}
{{- if .Values.minio.enabled -}}{{- .Values.minio.auth.rootUser -}}{{- else -}}{{- .Values.externalS3.accessKey -}}{{- end -}}
{{- end -}}

{{- define "flowspace.s3SecretKey" -}}
{{- if .Values.minio.enabled -}}{{- .Values.minio.auth.rootPassword -}}{{- else -}}{{- .Values.externalS3.secretKey -}}{{- end -}}
{{- end -}}

{{- define "flowspace.s3Bucket" -}}
{{- if .Values.minio.enabled -}}{{- .Values.minio.bucket -}}{{- else -}}{{- .Values.externalS3.bucket -}}{{- end -}}
{{- end -}}

{{/* S3 TLS / region / lookup: external overrides config defaults. */}}
{{- define "flowspace.s3TLSEnabled" -}}
{{- if .Values.minio.enabled -}}{{- .Values.config.s3TLSEnabled -}}{{- else -}}{{- .Values.externalS3.tlsEnabled -}}{{- end -}}
{{- end -}}

{{- define "flowspace.s3Region" -}}
{{- if .Values.minio.enabled -}}{{- .Values.config.s3Region -}}{{- else -}}{{- .Values.externalS3.region -}}{{- end -}}
{{- end -}}

{{- define "flowspace.s3BucketLookup" -}}
{{- if .Values.minio.enabled -}}{{- .Values.config.s3BucketLookup -}}{{- else -}}{{- .Values.externalS3.bucketLookup -}}{{- end -}}
{{- end -}}
