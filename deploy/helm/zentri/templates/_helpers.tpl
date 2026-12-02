{{- /* SPDX-License-Identifier: Apache-2.0 */ -}}

{{- define "zentri.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- /* The release's base name. Component names append to it, so it stays
under 52 characters. */ -}}
{{- define "zentri.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 52 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 52 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 52 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{- define "zentri.postgresql.fullname" -}}
{{- printf "%s-postgresql" (include "zentri.fullname" .) }}
{{- end }}

{{- define "zentri.ollama.fullname" -}}
{{- printf "%s-ollama" (include "zentri.fullname" .) }}
{{- end }}

{{- define "zentri.selectorLabels" -}}
app.kubernetes.io/name: {{ include "zentri.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{- define "zentri.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{ include "zentri.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{- /*
zentri.stringMap renders a map of labels or annotations with every value
quoted. Kubernetes wants strings, and values files and --set turn 8080 or
true into numbers and booleans.
*/ -}}
{{- define "zentri.stringMap" -}}
{{- range $k, $v := . }}
{{ $k | quote }}: {{ $v | toString | quote }}
{{- end }}
{{- end }}

{{- define "zentri.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "zentri.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{- define "zentri.image" -}}
{{- if .Values.image.digest }}
{{- printf "%s@%s" .Values.image.repository .Values.image.digest }}
{{- else }}
{{- printf "%s:%s" .Values.image.repository (default .Chart.AppVersion .Values.image.tag) }}
{{- end }}
{{- end }}

{{- /* The coordinator's secret files: each one configured becomes a file in
/etc/zentri/secrets and the _FILE variable that names it. */ -}}
{{- define "zentri.secretFiles" -}}
{{- $items := list
  (dict "env" "ZENTRI_BOOTSTRAP_ADMIN_TOKEN_FILE" "file" "bootstrap-admin-token" "cfg" .Values.bootstrapAdminToken)
  (dict "env" "ZENTRI_DATA_KEY_FILE" "file" "data-key" "cfg" .Values.dataKey)
  (dict "env" "ZENTRI_EMBED_API_KEY_FILE" "file" "embed-api-key" "cfg" .Values.models.embedApiKey)
  (dict "env" "ZENTRI_LLM_API_KEY_FILE" "file" "llm-api-key" "cfg" .Values.models.llmApiKey) }}
{{- range $items }}
{{- if or .cfg.existingSecret .cfg.value }}
- env: {{ .env }}
  file: {{ .file }}
  secret: {{ default (include "zentri.fullname" $) .cfg.existingSecret }}
  key: {{ .cfg.key }}
{{- end }}
{{- end }}
{{- end }}

{{- define "zentri.embedBaseURL" -}}
{{- if .Values.models.embedBaseURL }}
{{- .Values.models.embedBaseURL }}
{{- else if and .Values.ollama.enabled (eq .Values.models.embedder "ollama") }}
{{- printf "http://%s:11434" (include "zentri.ollama.fullname" .) }}
{{- end }}
{{- end }}

{{- /* The database URL env for the migrate init container (owner) or the
coordinator (app). With the bundled Postgres the password comes from its
Secret and Kubernetes expands $(DATABASE_PASSWORD) into the URL. */ -}}
{{- define "zentri.databaseEnv" -}}
{{- $root := .root }}
{{- $pg := $root.Values.postgresql }}
{{- if $pg.enabled }}
- name: DATABASE_PASSWORD
  valueFrom:
    secretKeyRef:
      name: {{ default (include "zentri.fullname" $root) $pg.auth.existingSecret }}
      key: {{ ternary $pg.auth.passwordKey $pg.auth.appPasswordKey (eq .role "owner") }}
- name: ZENTRI_DATABASE_URL
  value: {{ printf "postgres://%s:$(DATABASE_PASSWORD)@%s:5432/%s?sslmode=disable" (ternary $pg.auth.username "zentri_coordinator" (eq .role "owner")) (include "zentri.postgresql.fullname" $root) $pg.auth.database | quote }}
{{- else }}
- name: ZENTRI_DATABASE_URL
  valueFrom:
    secretKeyRef:
      name: {{ default (include "zentri.fullname" $root) $root.Values.database.existingSecret }}
      key: {{ ternary $root.Values.database.migrateUrlKey $root.Values.database.urlKey (eq .role "owner") }}
{{- end }}
{{- end }}

{{- /* Stops the render with a message when the values cannot work. The
coordinator checks its own settings at start, so this checks only what the
chart decides: where the database and the secrets come from. */ -}}
{{- define "zentri.validate" -}}
{{- $db := .Values.database }}
{{- $pg := .Values.postgresql }}
{{- $own := or $db.existingSecret $db.url $db.migrateUrl }}
{{- if and $pg.enabled $own }}
{{- fail "zentri: set postgresql.enabled or the database section, not both" }}
{{- end }}
{{- if not (or $pg.enabled $own) }}
{{- fail "zentri: no database. Set database.existingSecret (or database.url and database.migrateUrl) for your own Postgres, or postgresql.enabled=true for the evaluation database" }}
{{- end }}
{{- if and $db.existingSecret (or $db.url $db.migrateUrl) }}
{{- fail "zentri: set database.existingSecret or database.url and database.migrateUrl, not both" }}
{{- end }}
{{- if and $own (not $db.existingSecret) (not $db.url) }}
{{- fail "zentri: database.url is required: the URL the coordinator serves with, as zentri_coordinator" }}
{{- end }}
{{- if and $own .Values.migrations.enabled (not $db.existingSecret) (not $db.migrateUrl) }}
{{- fail "zentri: database.migrateUrl is required while migrations.enabled is true: the schema owner's URL. zentri_coordinator cannot run migrations" }}
{{- end }}
{{- if $pg.enabled }}
{{- if $pg.auth.existingSecret }}
{{- if or $pg.auth.password $pg.auth.appPassword }}
{{- fail "zentri: set postgresql.auth.existingSecret or postgresql.auth.password and appPassword, not both" }}
{{- end }}
{{- else }}
{{- range $name, $pw := dict "password" $pg.auth.password "appPassword" $pg.auth.appPassword }}
{{- if not $pw }}
{{- fail (printf "zentri: postgresql.auth.%s is required, or set postgresql.auth.existingSecret. The chart has no default password" $name) }}
{{- end }}
{{- if not (regexMatch "^[A-Za-z0-9._~-]+$" $pw) }}
{{- fail (printf "zentri: postgresql.auth.%s must be URL-safe: letters, digits, and . _ ~ -" $name) }}
{{- end }}
{{- end }}
{{- end }}
{{- end }}
{{- range $name, $cfg := dict "bootstrapAdminToken" .Values.bootstrapAdminToken "dataKey" .Values.dataKey "models.embedApiKey" .Values.models.embedApiKey "models.llmApiKey" .Values.models.llmApiKey }}
{{- if and $cfg.existingSecret $cfg.value }}
{{- fail (printf "zentri: set %s.existingSecret or %s.value, not both" $name $name) }}
{{- end }}
{{- end }}
{{- end }}
