{{- define "motte.name" -}}
{{- printf "%s-%s" .Release.Name .Chart.Name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- define "motte.selectorLabels" -}}
app.kubernetes.io/name: {{ .Chart.Name }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}
{{- define "motte.labels" -}}
{{ include "motte.selectorLabels" . }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" }}
{{- end -}}

{{- define "motte.ruleFiles" -}}
{{- if kindIs "slice" .Values.rules -}}
  {{- dict "rules.toml" .Values.rules | mustToJson -}}
{{- else -}}
  {{- .Values.rules | mustToJson -}}
{{- end -}}
{{- end -}}
