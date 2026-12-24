{{/*
Common helpers for the iogrid coordinator chart. Each microservice is
templated by iterating .Values.services in the per-resource templates;
this file centralises naming, labels, and per-service value merging.
*/}}

{{/* Fully qualified service name: <release>-<service> */}}
{{- define "iogrid.fullname" -}}
{{- printf "%s-%s" .Release.Name .svcName | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* Image reference: registry/repo:tag */}}
{{- define "iogrid.image" -}}
{{- $svc := .svcCfg -}}
{{- $registry := .Values.imageRegistry -}}
{{- printf "%s/%s:%s" $registry $svc.image.repository $svc.image.tag -}}
{{- end -}}

{{/* Standard labels applied to every resource */}}
{{- define "iogrid.labels" -}}
app.kubernetes.io/name: {{ .svcName }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/component: coordinator
app.kubernetes.io/part-of: iogrid
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{/* Selector labels (subset of labels — must be stable) */}}
{{- define "iogrid.selectorLabels" -}}
app.kubernetes.io/name: {{ .svcName }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{/*
Merge .Values.defaults with the per-service block. Returns a dict whose keys
follow .Values.defaults but with per-service overrides applied. Use as:
  {{- $cfg := include "iogrid.svcConfig" (dict "Values" .Values "svcName" $name "svcCfg" $svc) | fromYaml }}
*/}}
{{- define "iogrid.svcConfig" -}}
{{- $defaults := .Values.defaults -}}
{{- $svc := .svcCfg -}}
{{- $merged := merge (deepCopy $svc) $defaults -}}
{{- toYaml $merged -}}
{{- end -}}

{{/*
IOGRID_WORKLOAD_ACCOUNTS: the service account of each caller that shows who it is and
whose account is not called like the service. Those outside this chart are in
workloadAccounts.
*/}}
{{- define "iogrid.workloadAccounts" -}}
{{- $accounts := deepCopy .Values.workloadAccounts -}}
{{- range $name, $svc := .Values.services -}}
{{- if $svc.showsItselfTo -}}
{{- $_ := set $accounts $name (include "iogrid.fullname" (dict "Release" $.Release "svcName" $name)) -}}
{{- end -}}
{{- end -}}
{{- $list := list -}}
{{- range $name, $account := $accounts -}}{{- $list = append $list (printf "%s=%s" $name $account) -}}{{- end -}}
{{- join " " $list -}}
{{- end -}}

{{/*
One entry of allowFrom or allowTo, "<who>" or "<who>:<port>", as {who, port, peers}.
<who> is `ingress`, a key of networkPolicy.peers, or the name of a service. One that
is not in this chart is known by its name only. Use as:
  {{- $c := include "iogrid.connection" (dict "root" $ "entry" . "port" 8080) | fromYaml }}
*/}}
{{- define "iogrid.connection" -}}
{{- $part := splitList ":" .entry -}}
{{- $who := first $part -}}
{{- $peer := index .root.Values.networkPolicy.peers $who | default dict -}}
who: {{ $who }}
port: {{ if gt (len $part) 1 }}{{ last $part }}{{ else }}{{ $peer.port | default .port }}{{ end }}
peers:
{{- if eq $who "ingress" }}
  - namespaceSelector:
      matchLabels:
        kubernetes.io/metadata.name: {{ .root.Values.networkPolicy.ingressNamespace }}
{{- else if $peer }}
  {{- toYaml $peer.peers | nindent 2 }}
{{- else }}
  - podSelector:
      matchLabels:
        {{- if hasKey .root.Values.services $who }}
        {{- include "iogrid.selectorLabels" (dict "Release" .root.Release "svcName" $who) | nindent 8 }}
        {{- else }}
        app.kubernetes.io/name: {{ $who }}
        {{- end }}
{{- end }}
{{- end -}}
