{{- define "gvDetails" -}}
{{- $gv := . -}}

# {{ $gv.GroupVersionString }}

{{- /* A package comment that follows the licence header in one comment group
       arrives with the header in front of it; the page starts at "Package". */}}
{{ regexReplaceAll "(?s)^.*?(Package v1alpha1 )" $gv.Doc "${1}" | replace "<" "&lt;" | replace ">" "&gt;" }}

{{- if $gv.Kinds }}

## Kinds
{{- range $gv.SortedKinds }}
- {{ $gv.TypeForKind . | markdownRenderTypeLink }}
{{- end }}
{{ end }}

## Types

{{ range $gv.SortedTypes }}
{{ template "type" . }}
{{ end }}

{{- end -}}
