{{/* vim: set filetype=mustache: */}}
{{- define "volcengine-webhook.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "volcengine-webhook.fullname" -}}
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

{{- define "volcengine-webhook.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "volcengine-webhook.selfSignedIssuer" -}}
{{ printf "%s-selfsign" (include "volcengine-webhook.fullname" .) }}
{{- end -}}

{{- define "volcengine-webhook.rootCAIssuer" -}}
{{ printf "%s-ca" (include "volcengine-webhook.fullname" .) }}
{{- end -}}

{{- define "volcengine-webhook.rootCACertificate" -}}
{{ printf "%s-ca" (include "volcengine-webhook.fullname" .) }}
{{- end -}}

{{- define "volcengine-webhook.servingCertificate" -}}
{{ printf "%s-webhook-tls" (include "volcengine-webhook.fullname" .) }}
{{- end -}}
