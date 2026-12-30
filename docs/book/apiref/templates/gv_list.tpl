{{- /* One group to a page (--output-mode=group), so the page is the group's details alone. */ -}}
{{- define "gvList" -}}
{{- range . }}
{{ template "gvDetails" . }}
{{ end }}
{{- end -}}
