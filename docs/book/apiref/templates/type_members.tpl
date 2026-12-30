{{- /*
cell renders a Go doc comment as one table cell. The comments are written for
godoc, not for HTML: "<artist>-<uid>" is a placeholder, not a tag, so angle
brackets are escaped; a comment's hard-wrapped lines are joined, and only a
blank line breaks.
*/ -}}
{{- define "cell" -}}
{{- . | replace "<" "&lt;" | replace ">" "&gt;" | replace "|" "\\|" | replace "{" "\\{" | replace "}" "\\}" | replace "\n\n" "<br /><br />" | replace "\n" " " -}}
{{- end -}}

{{- define "type_members" -}}
{{- $field := . -}}
{{- if eq $field.Name "metadata" -}}
Refer to the Kubernetes API documentation for the fields of `metadata`.
{{- else -}}
{{ template "cell" $field.Doc }}
{{- end -}}
{{- end -}}
