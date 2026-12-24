{{- /*
iogrid.workloads: what the product consists of. Deployments, files, network policies and the function
test are all made from this table; a new call between two workloads needs a line here and nowhere else.
  port      the port its callers use (default 8080)
  h2c       it takes long-lived HTTP/2 streams from provider machines
  public    the public gateway reaches it, on the paths of iogrid.routes only
  database  alias of the database it reads and writes
  calls     whom it calls; <name>:<port> is one more port of a workload already named
  uses      cache, events, mail, google, sign-in, internet: what else it reaches, when that is configured
  files     its secret files, by their names in iogrid.secretFiles
  copies    2: two pods on two nodes, and a disruption budget. Only for a service that keeps nothing in memory
            that the other one needs; ../README.md, "Copies", has the reason for each. Default 1
  rolling   true: an update starts a new pod before it stops an old one. Only for a service of which two
            versions may run at the same time; the others change their tables at start
  idle      true: no pod, because the product is not told to run it
  kind      job or store: rendered by a template of its own
*/ -}}
{{- define "iogrid.workloads" -}}
identity-svc:
  public: true
  database: identity
  uses: [cache, mail, google]
  files: [service-token, identity-internal, jwt-signing]
providers-svc:
  public: true
  h2c: true
  database: providers
  uses: [events]
  files: [service-token]
workloads-svc:
  public: true
  h2c: true
  database: workloads
  calls: [providers-svc, build-gateway]
  files: [service-token, dispatch-token]
antiabuse-svc:
  database: antiabuse
  # Lists of phishing sites.
  uses: [cache, events, internet]
billing-svc:
  copies: 2
  database: billing
  uses: [events]
gateway-bff:
  public: true
  calls: [identity-svc, providers-svc, workloads-svc, vpn-svc, vpn-gateway, billing-svc, antiabuse-svc]
  files: [service-token]
vpn-svc:
  public: true
  h2c: true
  database: vpn
  calls: [providers-svc, billing-svc]
  uses: [events]
  files: [service-token]
vpn-gateway: {}
web:
  copies: 2
  rolling: true
  public: true
  port: 3000
  database: web
  calls: [gateway-bff, identity-svc]
  uses: [mail, google, sign-in]
  files: [service-token, web-session]
admin:
  copies: 2
  rolling: true
  public: true
  port: 3000
  database: admin
  calls: [gateway-bff, providers-svc]
  uses: [mail, google, sign-in]
  files: [service-token, admin-session]
build-gateway:
  idle: {{ not .Values.builds.enabled }}
  public: {{ .Values.builds.enabled }}
  database: build
  calls: [identity-svc, providers-svc, workloads-svc, billing-svc]
  # internet: the addresses customers want to be told at.
  uses: [events, internet]
  files: [service-token, identity-internal, dispatch-token, build-database, build-api-key, build-storage-id, build-storage-secret, build-secrets-key]
proxy-gateway:
  idle: {{ not .Values.proxy.enabled }}
  port: 8443
  calls: [workloads-svc, "workloads-svc:9091", billing-svc, antiabuse-svc]
  uses: [cache, events]
  files: [service-token, proxy-certificate, proxy-key]
{{- if .Values.transparencyReport.enabled }}
report:
  kind: job
  calls: [gateway-bff]
  files: [service-token]
{{- end }}
{{- if .Values.cache.install }}
cache:
  kind: store
  port: 6379
  files: [cache-password]
{{- end }}
{{- if .Values.events.install }}
events:
  kind: store
  port: 4222
  files: [events-password]
{{- end }}
{{- end }}

{{- /*
iogrid.secretFiles: every secret file, its environment variable and where the value comes from:
  generated  made once by the birth Job; the value is the length. only: the one workload that may read
             it, else every service account of the Organization's namespace can
  stored     the name under which the Organization stored it; an entry with an empty name does not exist
*/ -}}
{{- define "iogrid.secretFiles" -}}
{{- $v := .Values }}
service-token: {env: IOGRID_SERVICE_TOKEN_FILE, generated: 48}
identity-internal: {env: IDENTITY_INTERNAL_TOKEN_FILE, generated: 48}
dispatch-token: {env: BUILD_GATEWAY_DISPATCH_TOKEN_FILE, generated: 48}
jwt-signing: {env: JWT_SIGNING_SECRET_FILE, generated: 64, only: identity-svc}
web-session: {env: AUTH_SECRET_FILE, generated: 48, only: web}
admin-session: {env: AUTH_SECRET_FILE, generated: 48, only: admin}
{{- if $v.cache.install }}
cache-password: {env: REDIS_PASSWORD_FILE, generated: 32}
{{- else }}
cache-password: {env: REDIS_PASSWORD_FILE, stored: {{ $v.cache.credential | quote }}}
{{- end }}
{{- if $v.events.install }}
events-password: {env: NATS_CREDENTIALS_FILE, generated: 32}
{{- else }}
events-password: {env: NATS_CREDENTIALS_FILE, stored: {{ $v.events.credential | quote }}}
{{- end }}
mail-password: {env: SMTP_PASSWORD_FILE, stored: {{ $v.mail.credential | quote }}}
app-mail-password: {env: EMAIL_SERVER_PASSWORD_FILE, stored: {{ $v.mail.credential | quote }}}
google-secret: {env: GOOGLE_CLIENT_SECRET_FILE, stored: {{ $v.google.credential | quote }}}
build-database: {env: DATABASE_URL_FILE, stored: {{ ternary "" $v.builds.databaseCredential (hasKey ($v.bindings | default dict) "build") | quote }}}
build-api-key: {env: BUILD_GATEWAY_STATIC_API_KEY_FILE, stored: {{ $v.builds.apiKeyCredential | quote }}}
build-storage-id: {env: BUILD_GATEWAY_S3_ACCESS_KEY_ID_FILE, stored: {{ $v.builds.storageKeyIdCredential | quote }}}
build-storage-secret: {env: BUILD_GATEWAY_S3_SECRET_ACCESS_KEY_FILE, stored: {{ $v.builds.storageKeyCredential | quote }}}
{{- if $v.builds.enabled }}
# What customers' signing keys are encrypted with. Without it their open builds cannot be read any more.
build-secrets-key: {env: BUILD_GATEWAY_SECRETS_KEY_FILE, generated: 64, only: build-gateway}
{{- end }}
proxy-certificate: {env: TLS_CERT_PATH, stored: {{ $v.proxy.certificateCredential | quote }}}
proxy-key: {env: TLS_KEY_PATH, stored: {{ $v.proxy.keyCredential | quote }}}
{{- end }}

{{- /*
iogrid.files: the secret files of one workload, or of the function test, as a JSON list of
{file, env, path, key}. Arguments: root, name.
*/ -}}
{{- define "iogrid.files" -}}
{{- $root := .root }}
{{- $w := get (include "iogrid.workloads" $root | fromYaml) .name | default dict }}
{{- $names := ternary (list "service-token" "events-password") ($w.files | default list) (eq .name "function-test") }}
{{- if has "cache" ($w.uses | default list) }}{{ $names = append $names "cache-password" }}{{ end }}
{{- if has "events" ($w.uses | default list) }}{{ $names = append $names "events-password" }}{{ end }}
{{- if has "mail" ($w.uses | default list) }}{{ $names = append $names (ternary "app-mail-password" "mail-password" (eq (int $w.port) 3000)) }}{{ end }}
{{- if has "google" ($w.uses | default list) }}{{ $names = append $names "google-secret" }}{{ end }}
{{- $all := include "iogrid.secretFiles" $root | fromYaml }}
{{- $area := printf "mounted/data/%s" $root.Release.Namespace }}
{{- $out := list }}
{{- range $n := $names }}
{{- $s := get $all $n | default dict }}
{{- if $s.generated }}
{{- $of := ternary (printf "sa/%s-%s" $root.Release.Name $s.only) "shared" (hasKey $s "only") }}
{{- $out = append $out (dict "file" $n "env" $s.env "path" (printf "%s/%s/%s-%s/e%d" $area $of $root.Release.Name $n (include "iogrid.epoch" (dict "root" $root "name" $n) | int)) "key" "password") }}
{{- else if $s.stored }}
{{- $out = append $out (dict "file" $n "env" $s.env "path" (printf "%s/shared/user-%s/e1" $area $s.stored) "key" "value") }}
{{- end }}
{{- end }}
{{- toJson $out }}
{{- end }}

{{- define "iogrid.epoch" -}}
{{- get (.root.Values.secretsBirth.epochs | default dict) .name | default 1 | int -}}
{{- end }}

{{- /*
iogrid.class: the SecretProviderClass of one database (root, database) or of the files of one workload
(root, name), as JSON {name, spec}. The name ends in a hash of the spec: Helm changes a class only after
the Deployments, so at an update a new pod would mount the old list from a class of the same name and keep
the old passwords. A class with a new name does not exist yet, and the pod waits for it.
*/ -}}
{{- define "iogrid.class" -}}
{{- $root := .root }}
{{- $of := "" }}
{{- $objects := list }}
{{- if .database }}
{{- $of = printf "database-%s" .database }}
{{- $path := (get $root.Values.bindings .database).path }}
{{- range list "type" "provider" "host" "port" "database" "username" "password" "sslmode" "ca.crt" }}
{{- $objects = append $objects (printf "- {objectName: %s, secretPath: %s, secretKey: %s}" . $path .) }}
{{- end }}
{{- else }}
{{- $of = printf "%s-files" .name }}
{{- range include "iogrid.files" (dict "root" $root "name" .name) | fromJsonArray }}
{{- $objects = append $objects (printf "- {objectName: %s, secretPath: %s, secretKey: %s}" .file .path .key) }}
{{- end }}
{{- end }}
{{- $spec := dict "provider" "openbao" "parameters" (dict "openbaoAddress" (include "iogrid.openbao" $root) "roleName" $root.Values.openbao.role "audience" "openbao" "objects" (join "\n" $objects)) }}
{{- $hash := toJson $spec | sha256sum | trunc 10 }}
{{- toJson (dict "name" (printf "%s-%s-%s" $root.Release.Name $of $hash) "spec" $spec) }}
{{- end }}

{{- /* iogrid.aliases: the databases of spec.requires, and `build` for the day the platform binds a ninth one. */ -}}
{{- define "iogrid.aliases" -}}
{{- toJson (dict "required" (list "identity" "providers" "workloads" "antiabuse" "billing" "vpn" "web" "admin") "optional" (list "build")) -}}
{{- end }}

{{- /*
iogrid.bound: "true" when the databases are bound, else empty: then no template renders an object.
Once they are, everything else must be there too. What is missing is said at once and in full, because a
half-configured product would start, take customers' traffic and lose the record of it.
*/ -}}
{{- define "iogrid.bound" -}}
{{- $v := .Values }}
{{- $bindings := $v.bindings | default dict }}
{{- if $bindings }}
{{- $no := list }}
{{- $aliases := include "iogrid.aliases" . | fromJson }}
{{- $paths := dict }}
{{- range $alias, $_ := $bindings }}
{{- if not (has $alias (concat $aliases.required $aliases.optional)) }}{{ $no = append $no (printf "bindings.%s: the Blueprint requires no database %s" $alias $alias) }}{{ end }}
{{- end }}
{{- range $alias := concat $aliases.required $aliases.optional }}
{{- $b := get $bindings $alias }}
{{- if kindIs "map" $b }}
{{- if ne (printf "%v/%v" $b.capability $b.contract) "postgres/v1" }}{{ $no = append $no (printf "bindings.%s is %v/%v, not postgres/v1" $alias $b.capability $b.contract) }}{{ end }}
{{- /* The platform names it after the alias; whoever installs by hand may have ordered it under another name.
     The namespace is not compared: the store lets a pod read its own alone, and the sample renders in any. */ -}}
{{- if not (regexMatch "^mounted/data/[a-z0-9]([-a-z0-9]*[a-z0-9])?/shared/binding-[a-z0-9]([-a-z0-9]*[a-z0-9])?/e[1-9][0-9]*$" (toString $b.path)) }}{{ $no = append $no (printf "bindings.%s.path %q is not mounted/data/<namespace>/shared/binding-<name>/e<number>" $alias (toString $b.path)) }}
{{- else if hasKey $paths $b.path }}{{ $no = append $no (printf "bindings.%s.path is also bindings.%s.path: each service needs a database of its own" $alias (get $paths $b.path)) }}
{{- else }}{{ $_ := set $paths $b.path $alias }}{{ end }}
{{- if ne (toString $b.mountPath) (printf "/bindings/%s" $alias) }}{{ $no = append $no (printf "bindings.%s.mountPath %q is not /bindings/%s" $alias (toString $b.mountPath) $alias) }}{{ end }}
{{- else if has $alias $aliases.required }}{{ $no = append $no (printf "bindings.%s is missing: all eight databases are needed" $alias) }}
{{- end }}
{{- end }}
{{- if gt (len .Release.Name) 42 }}{{ $no = append $no (printf "the name %s has more than 42 characters" .Release.Name) }}{{ end }}
{{- range $name := list "web" "api" "admin" }}
{{- if not (include "iogrid.host" (dict "root" $ "name" $name)) }}{{ $no = append $no (printf "route.hosts.%s: the platform passed no host name for the endpoint %s" $name $name) }}{{ end }}
{{- end }}
{{- range $store := list "cache" "events" }}
{{- $s := get $v $store }}
{{- if and $s.install $s.host }}{{ $no = append $no (printf "%s.install and %s.host are both set: remove one" $store $store) }}
{{- else if and (not $s.install) (not $s.host) }}{{ $no = append $no (printf "%s.install is off and %s.host is empty: switch one on or name one" $store $store) }}
{{- else if and $s.host (not $s.podLabels) }}{{ $no = append $no (printf "%s.podLabels is empty: the network policies need the labels of its pods" $store) }}{{ end }}
{{- end }}
{{- if and $v.events.install (hasPrefix "active-" (toString (dig "openova" "topology" "mode" "" ($v | toJson | fromJson)))) }}{{ $no = append $no "events.install keeps its records on a volume of one region: a placement in several regions needs an event server that is replicated, named in events.host" }}{{ end }}
{{- if not $v.secretsBirth.install }}{{ $no = append $no "secretsBirth.install is off: the passwords and keys of the product do not exist" }}{{ end }}
{{- if and (or $v.cache.install $v.events.install $v.secretsBirth.install) (not $v.global.imageRegistry) }}{{ $no = append $no "global.imageRegistry is empty: cache.install, events.install and secretsBirth.install pull their images through the registry of the Sovereign" }}{{ end }}
{{- if and $v.events.host (ne (empty $v.events.username) (empty $v.events.credential)) }}{{ $no = append $no "events.username and events.credential belong together: the stored value is the password of that user" }}{{ end }}
{{- if ne (empty $v.mail.username) (empty $v.mail.credential) }}{{ $no = append $no "mail.username and mail.credential belong together: set both or neither" }}{{ end }}
{{- if and $v.mail.username (not $v.mail.tls) }}{{ $no = append $no "mail.tls is off, but the services never send mail.username and its password without encryption: switch it on, or use a server that needs no login" }}{{ end }}
{{- if and $v.signIn.issuer (not (regexMatch "^https://([a-z0-9]([a-z0-9-]*[a-z0-9])?[.])+[a-z0-9-]+/realms/[a-z0-9-]+$" $v.signIn.issuer)) }}{{ $no = append $no "signIn.issuer is not of the form https://<host>/realms/<realm>" }}{{ end }}
{{- if and $v.signIn.enabled (not (and $v.signIn.issuer $v.signIn.name)) }}{{ $no = append $no "signIn.enabled needs signIn.issuer and signIn.name" }}{{ end }}
{{- if ne (empty $v.google.clientId) (empty $v.google.credential) }}{{ $no = append $no "google.clientId and google.credential belong together: set both or neither" }}{{ end }}
{{- if $v.builds.enabled }}
{{- if not (or (hasKey $bindings "build") $v.builds.databaseCredential) }}{{ $no = append $no "builds.enabled needs a database: bindings.build or builds.databaseCredential" }}{{ end }}
{{- range $k := list "storageAddress" "storageBucket" "storageKeyIdCredential" "storageKeyCredential" "apiKeyCredential" "workspace" "user" }}{{ if not (get $v.builds $k) }}{{ $no = append $no (printf "builds.enabled needs builds.%s" $k) }}{{ end }}{{ end }}
{{- if and $v.builds.storageAddress (not (regexMatch "^https://([a-z0-9]([a-z0-9-]*[a-z0-9])?[.])+[a-z0-9-]+/?$" $v.builds.storageAddress)) }}{{ $no = append $no "builds.storageAddress is not of the form https://<host>: the network policy opens port 443 alone" }}{{ end }}
{{- if lt (int $v.builds.storageMegabytes) 500 }}{{ $no = append $no "builds.storageMegabytes is below 500, the largest result of one build" }}{{ end }}
{{- end }}
{{- if $v.proxy.enabled }}
{{- range $k := list "address" "certificateCredential" "keyCredential" }}{{ if not (get $v.proxy $k) }}{{ $no = append $no (printf "proxy.enabled needs proxy.%s" $k) }}{{ end }}{{ end }}
{{- end }}
{{- $secrets := include "iogrid.secretFiles" . | fromYaml }}
{{- range $name, $number := $v.secretsBirth.epochs | default dict }}
{{- if not (get (get $secrets $name | default dict) "generated") }}{{ $no = append $no (printf "secretsBirth.epochs.%s: this installation makes no value of that name" $name) }}
{{- else if not (regexMatch "^[1-9][0-9]*$" (toString $number)) }}{{ $no = append $no (printf "secretsBirth.epochs.%s is %v, not a number from 1 on" $name $number) }}{{ end }}
{{- end }}
{{- range $v.databaseRanges }}
{{- if not (regexMatch "^((25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])[.]){3}(25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])/([89]|[12][0-9]|3[0-2])$" (toString .)) }}{{ $no = append $no (printf "databaseRanges: %q is not an address range with a prefix from /8 to /32, such as 10.20.0.0/16" (toString .)) }}{{ end }}
{{- end }}
{{- range $v.carrierNatAddresses }}
{{- if not (regexMatch "^((25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])[.]){3}(25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])(/([89]|[12][0-9]|3[0-2]))?$" (toString .)) }}{{ $no = append $no (printf "carrierNatAddresses: %q is neither an address nor a range such as 203.0.113.0/24" (toString .)) }}
{{- else if regexMatch "^(0|10|127|169[.]254|192[.]168|172[.](1[6-9]|2[0-9]|3[01])|100[.](6[4-9]|[7-9][0-9]|1[01][0-9]|12[0-7]))[.]" (toString .) }}{{ $no = append $no (printf "carrierNatAddresses: %q is private, so it is a load balancer and no carrier: homes would be told a wrong address" (toString .)) }}{{ end }}
{{- end }}
{{- range $f, $s := $secrets }}
{{- if and $s.stored (not (regexMatch "^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$" $s.stored)) }}{{ $no = append $no (printf "%q is not the name of a stored credential: at most 40 small letters, digits and hyphens" $s.stored) }}{{ end }}
{{- end }}
{{- if $no }}{{ fail (printf "bp-iogrid: this installation is not complete:\n  - %s" (join "\n  - " (uniq $no))) }}{{ end -}}
true
{{- end }}
{{- end }}

{{- /* iogrid.host: a public host name. Arguments: root, name (web, api, admin, build). */ -}}
{{- define "iogrid.host" -}}
{{- $name := .name }}
{{- $host := get .root.Values.route.hosts $name }}
{{- range $e := dig "openova" "endpoints" list (.root.Values | toJson | fromJson) }}
{{- if and (not $host) (eq (toString $e.name) $name) }}{{ $host = $e.hostname }}{{ end }}
{{- end }}
{{- if and (not $host) (eq $name "build") }}{{ $host = printf "build-%s" (include "iogrid.host" (dict "root" .root "name" "web")) }}{{ end }}
{{- if and $host (not (regexMatch "^([a-z0-9]([a-z0-9-]*[a-z0-9])?[.])+[a-z0-9-]+$" $host)) }}{{ fail (printf "bp-iogrid: route.hosts.%s: %q is not a host name" $name $host) }}{{ end }}
{{- $host }}
{{- end }}

{{- define "iogrid.selector" -}}
app.kubernetes.io/name: bp-iogrid
app.kubernetes.io/instance: {{ .root.Release.Name }}
app.kubernetes.io/component: {{ .name }}
{{- end }}

{{- /* iogrid.labels: the labels of every object. Arguments: root, name (the workload it belongs to). */ -}}
{{- define "iogrid.labels" -}}
{{ include "iogrid.selector" . }}
app.kubernetes.io/version: {{ .root.Chart.AppVersion | quote }}
app.kubernetes.io/part-of: iogrid
app.kubernetes.io/managed-by: {{ .root.Release.Service }}
catalyst.openova.io/blueprint: bp-iogrid
{{- end }}

{{- /*
iogrid.image: an image of the product. With global.imageRegistry an image of the platform is found there under
its own path, and any other image of ghcr.io below proxy-ghcr/. imagesDirect leaves the name as it is.
Arguments: root, name.
*/ -}}
{{- define "iogrid.image" -}}
{{- $i := get .root.Values.images .name }}
{{- $repository := $i.repository }}
{{- if and .root.Values.global.imageRegistry (not .root.Values.imagesDirect) }}
{{- $path := rest (splitList "/" $repository) | join "/" }}
{{- if and (hasPrefix "ghcr.io/" $repository) (not (hasPrefix "openova-io/" $path)) }}{{ $path = printf "proxy-ghcr/%s" $path }}{{ end }}
{{- $repository = printf "%s/%s" (trimSuffix "/" .root.Values.global.imageRegistry) $path }}
{{- end }}
{{- printf "%s:%s" $repository ($i.tag | default .root.Chart.AppVersion | toString) }}{{ with $i.digest }}@{{ . }}{{ end }}
{{- end }}

{{- /* iogrid.helperImage: an image of others, through the registry of the Sovereign. Arguments: root, name. */ -}}
{{- define "iogrid.helperImage" -}}
{{- printf "%s/proxy-dockerhub/%s" (trimSuffix "/" .root.Values.global.imageRegistry) (get .root.Values.helperImages .name) }}
{{- end }}

{{- /* iogrid.openbao: the address the files are fetched from. */ -}}
{{- define "iogrid.openbao" -}}
{{- .Values.openbao.address | default (include "openova.openbao.address" .) }}
{{- end }}

{{- define "iogrid.podSecurity" -}}
runAsNonRoot: true
runAsUser: 65532
runAsGroup: 65532
fsGroup: 65532
seccompProfile: {type: RuntimeDefault}
{{- end }}

{{- define "iogrid.containerSecurity" -}}
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
capabilities: {drop: [ALL]}
{{- end }}

{{- /*
iogrid.podSpec: what every pod of the release has in common. Arguments: root, name; account (default: name).
*/ -}}
{{- define "iogrid.podSpec" -}}
serviceAccountName: {{ .root.Release.Name }}-{{ .account | default .name }}
# No workload talks to the Kubernetes API.
automountServiceAccountToken: false
enableServiceLinks: false
{{- with .root.Values.imagePullSecrets }}
imagePullSecrets: {{- toYaml . | nindent 2 }}
{{- end }}
securityContext: {{- include "iogrid.podSecurity" . | nindent 2 }}
{{- end }}

{{- /* iogrid.signsIn: not empty for a workload that signs people in at the platform. Arguments: root, name. */ -}}
{{- define "iogrid.signsIn" -}}
{{- $w := get (include "iogrid.workloads" .root | fromYaml) .name | default dict }}
{{- if and .root.Values.signIn.enabled (has "sign-in" ($w.uses | default list)) }}true{{ end }}
{{- end }}

{{- /* iogrid.mounts and iogrid.volumes: the secret files, the database binding and /tmp. Arguments: root, name; database. */ -}}
{{- define "iogrid.mounts" -}}
{{- if include "iogrid.files" . | fromJsonArray }}
- {name: files, mountPath: /var/run/secrets/iogrid, readOnly: true}
{{- end }}
{{- with .database }}
- {name: database, mountPath: {{ printf "/bindings/%s" . }}, readOnly: true}
{{- end }}
{{- if include "iogrid.signsIn" . }}
- {name: sign-in, mountPath: /var/run/secrets/iogrid-sign-in, readOnly: true}
{{- end }}
- {name: tmp, mountPath: /tmp}
{{- end }}

{{- define "iogrid.volumes" -}}
{{- if include "iogrid.files" . | fromJsonArray }}
- name: files
  csi:
    driver: secrets-store.csi.k8s.io
    readOnly: true
    volumeAttributes: {secretProviderClass: {{ get (include "iogrid.class" (dict "root" .root "name" .name) | fromJson) "name" }}}
{{- end }}
{{- with .database }}
- name: database
  csi:
    driver: secrets-store.csi.k8s.io
    readOnly: true
    volumeAttributes: {secretProviderClass: {{ get (include "iogrid.class" (dict "root" $.root "database" .) | fromJson) "name" }}}
{{- end }}
{{- if include "iogrid.signsIn" . }}
# The one Kubernetes Secret of the product: the platform's bridge hands a client's secret over in no other way.
- name: sign-in
  secret:
    secretName: {{ .root.Release.Name }}-oidc
    defaultMode: 0440
    items: [{key: client-secret, path: client-secret}]
{{- end }}
- {name: tmp, emptyDir: {}}
{{- end }}

{{- /* iogrid.address: http://<release>-<name>:<port> of a workload. Arguments: root, name. */ -}}
{{- define "iogrid.address" -}}
http://{{ .root.Release.Name }}-{{ .name }}:8080
{{- end }}

{{- /* iogrid.eventsAddress and iogrid.cacheAddress: without the password, which is in a file. */ -}}
{{- define "iogrid.eventsAddress" -}}
{{- $e := .Values.events -}}
{{- if $e.install -}}nats://iogrid@{{ .Release.Name }}-events:4222
{{- else -}}nats://{{ with $e.username }}{{ . }}@{{ end }}{{ $e.host }}:{{ int $e.port }}
{{- end -}}
{{- end }}
{{- define "iogrid.cacheAddress" -}}
{{- $c := .Values.cache -}}
{{- if $c.install -}}redis://{{ .Release.Name }}-cache:6379/0
{{- else -}}redis://{{ $c.host }}:{{ int $c.port }}/0
{{- end -}}
{{- end }}

{{- /*
iogrid.routes: the closed list of what is public, by host. Whatever is not here is closed, also for a
service that has an open path: the services trust their callers inside the release. Never publish a
prefix of a service. tests/routes.sh holds the other half, the paths that must be open and closed.
*/ -}}
{{- define "iogrid.routes" -}}
web:
  - service: web
    paths: [{PathPrefix: /}]
admin:
  - service: admin
    paths: [{PathPrefix: /}]
api:
  # The two streams of a provider machine, open for days, what it reports, and the files of its builds.
  - service: workloads-svc
    paths:
      - {Exact: /iogrid.workloads.v1.WorkloadDispatchService/Dispatch}
      - {RegularExpression: "^/v1/providers/[^/]+/assigned-workloads(/[^/]+/(status|logs|source|artifacts/[^/]+))?$"}
  - service: providers-svc
    paths:
      - {Exact: /iogrid.providers.v1.SchedulingService/StreamHeartbeats}
      - {Exact: /api/v1/providers/pair}
      # Tells a home the address it comes from; without it the home offers neither proxy nor VPN.
      - {Exact: /api/v1/providers/address}
      - {RegularExpression: "^/api/v1/providers/[^/]+/capabilities$"}
  - service: vpn-svc
    paths:
      - {RegularExpression: "^/v1/vpn/regions(/[^/]+/providers)?$"}
      - {RegularExpression: "^/v1/vpn/sessions(/[^/]+(/(confirm|refresh|terminate|failover|heartbeat|bind-provider|bind-customer-wg-key))?)?$"}
      - {RegularExpression: "^/v1/vpn/customers/[^/]+/sessions(/terminate-all)?$"}
      - {RegularExpression: "^/v1/vpn/providers/[^/]+/(register|candidates|health|offline|assigned-sessions|bound-sessions)$"}
  - service: identity-svc
    paths:
      - {Exact: /v1/auth/magic-link/request}
      - {Exact: /v1/auth/magic-link/complete}
      - {Exact: /v1/auth/refresh}
      - {Exact: /v1/auth/sign-out}
  # gateway-bff checks every caller itself: its whole purpose is to be public.
  - service: gateway-bff
    paths:
      - {Exact: /healthz}
      - {PathPrefix: /api/v1}
      - {PathPrefix: /status}
{{- if .Values.builds.enabled }}
build:
  - service: build-gateway
    paths:
      - {Exact: /v1/xcode-versions}
      - {RegularExpression: "^/v1/builds(/[^/]+(/logs|/source|/artifacts/[^/]+)?)?$"}
{{- end }}
{{- end }}
