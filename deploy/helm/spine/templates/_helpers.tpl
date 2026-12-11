{{- define "spine.labels" -}}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/part-of: spine
helm.sh/chart: {{ .Chart.Name }}-{{ .Chart.Version }}
{{- end -}}
