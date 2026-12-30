# Monitoring

Every Clustarr process exposes Prometheus metrics, writes structured logs and can export traces.
This page is how to turn each on; the full catalogue of metrics and log fields is in the
[observability reference](../../05_reference/03_observability.md).

## Metrics

The manager and every agent serve `/metrics` over HTTPS on port `8443`, behind Kubernetes
authentication and authorization. A scraper therefore needs a ServiceAccount bound to the
`<release>-metrics-reader` ClusterRole the chart creates.

With the Prometheus Operator installed, let the chart render the ServiceMonitors:

```yaml
metrics:
  serviceMonitor:
    enabled: true
    interval: 30s
    additionalLabels:
      release: kube-prometheus-stack   # whatever your Prometheus selects on
  prometheusRule:
    enabled: true                      # an alert on NATS slow-consumer drops
```

```bash
kubectl create clusterrolebinding prometheus-clustarr-metrics \
  --clusterrole=clustarr-metrics-reader \
  --serviceaccount=monitoring:prometheus
```

For a scraper that cannot speak TLS to a pod, `metrics.secure: false` serves the same port as
plain HTTP. Anyone who can reach a pod can then read its metrics, so restrict that with a
NetworkPolicy where it matters.

Every series is prefixed `clustarr_` and uses base units. None is labelled by title, path or
release name, so the metrics never describe what is in your library.

### The Grafana dashboard

```yaml
metrics:
  grafanaDashboard:
    enabled: true
    namespace: monitoring         # where your Grafana's sidecar looks
    labels:
      grafana_dashboard: "1"
```

The chart ships one dashboard of the `clustarr_*` series, as a ConfigMap that Grafana's
dashboard sidecar loads: work queues and dispatch, search, downloads and imports, transcoding,
markers and subtitles, Live TV, NATS, and each pod's resources. It needs no Prometheus Operator.

### In the web UI

The web UI's dashboard draws its own charts from the same Prometheus; see
[The dashboard's charts](../06_web-ui/00.md#the-dashboards-charts).

## Logs

Logs are JSON, one record a line, each naming its `subsystem` (`catalog.metadata`,
`livetv.tuner`, ...). The level is set for everything and per subsystem, and a change reaches
running pods within ten seconds, with no restart:

```yaml
global:
  logging:
    level: info                   # trace, debug, info, warn, error, fatal
    format: json
    subsystems:
      livetv: warn
      livetv.tuner: trace         # a dotted prefix covers everything below it
```

The chart writes these to one ConfigMap, `<release>-logging`, mounted into every pod, including
the engine and transcode pods the manager creates. For a quick look you can edit the ConfigMap
directly; the next `helm upgrade` puts the values back.

```bash
kubectl -n clustarr-system logs deploy/clustarr-manager | jq -c 'select(.level=="ERROR")'
```

A pod's logs go with the pod, so for anything you will want after a restart, collect them into a
log store. Every record carries `service.name`, `service.version` and, inside a traced
operation, `trace_id`, so one identifier finds every line of one piece of work across processes.

## Traces

Every binary can export OpenTelemetry traces over OTLP, off by default. Spans cover every
reconcile, every work handler, every call to an indexer or metadata provider and every import,
and a trace follows an item from wanted to subtitled across the processes that touched it. The
flags and the propagation are described in the
[observability reference](../../05_reference/03_observability.md#traces).

## Health

Each process answers `/healthz` and `/readyz` for Kubernetes' probes. Beyond the pods, the
resources say whether they work:

```bash
kubectl -n clustarr-system get rootfolders,indexers,downloadclients,metadataproviders
kubectl -n clustarr-system get subtitleproviders,importlists,iptvproviders
kubectl get qualityprofiles,transcodeprofiles,subtitleprofiles
```

A `Ready` or `Healthy` column that is not `True` is the first place to look; `kubectl describe`
shows the condition's reason and message.
