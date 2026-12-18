# Motte Helm chart

The chart runs one worker and uses the Recreate strategy to avoid overlapping cleanup workers during upgrades. Avoid running multiple releases against the same media.

## Upgrade from 0.3.x with Flux

When the chart and HelmRelease values change together, Flux can render the new values with the previous OCI artifact. Chart 0.3.x serializes structured values as invalid TOML. Migrate in two reconciliations.

1. Update the OCIRepository to 0.4.0 or later. Keep the existing TOML values and any security patches. Wait for the HelmRelease to report a successful upgrade with the new chart version.
2. Switch to YAML or existing ConfigMaps. Move Deployment annotations to `deploymentAnnotations` and remove any patch that sets `automountServiceAccountToken: false`. Check the new pod before enabling live actions.

Motte includes the exact CEL text in the grace timer and webhook receipt keys. Preserve whitespace in `when` when migrating a live rule to keep its state.

## Edit rules in YAML

Set `config` to a mapping of [Motte settings](../../README.md#configuration). The chart serializes them to TOML and mounts the result at `/etc/motte/motte.toml`. Keep API keys and webhook tokens in a Secret. Pass them through `envFrom` or `env[].valueFrom.secretKeyRef`.

```yaml
envFrom:
  - secretRef:
      name: motte # MOTTE_MIRU_API_KEY and MOTTE_RADARR_API_KEY
config:
  dry_run: true
  miru_url: http://miru:8080
  radarr_url: http://radarr:7878
  grace: 720h
rules:
  - name: old-movies
    scope: movie
    action: delete
    when: >-
      age >= duration("4320h") &&
      idle >= duration("4320h")
```

A list creates `rules.toml`. To group rules into files under `/etc/motte/rules.d`, use filenames as keys. Each file accepts any number of rules with unique names. Quote a constant CEL expression such as `"true"` so YAML keeps it a string.

```yaml
rules:
  movies.toml:
    - name: watched
      scope: movie
      action: delete
      when: 'size(watched_by) > 0 && watched_idle > duration("720h")'
    - name: never-played
      scope: movie
      action: delete
      enabled: false
      grace: 1440h
      when: 'plays == 0 && age > duration("4320h")'
```

The [values schema](values.schema.json) validates field names and types. Motte checks CEL expressions and scope/action combinations at startup. Show and episode rules need Sonarr credentials. Webhooks need a URL. Keep the HTTP listener on port 8080 and use the default rules directory with the chart mounts.

### Existing ConfigMaps

You can supply either file source independently. Omit `config` when setting `existingConfigMap`, and omit `rules` when setting `existingRulesConfigMap`. The maps must exist in the release namespace. With both sources external the chart creates no ConfigMap.

```yaml
existingConfigMap:
  name: motte-config
  key: motte.toml # default
existingRulesConfigMap:
  name: motte-rules
  keys: [movies.toml, shows.toml] # omit to mount all keys
```

To use one ConfigMap for both sources, set both names to that map and list just the rule filenames in `keys`. This keeps the main configuration out of the rule directory.

Motte reads files on startup. The chart rolls the pod when its own files change. For external files, the [Flux example](../../examples/kustomize) uses `configMapGenerator` with hashed names. Its `nameReference` configuration rewrites both names inside the HelmRelease so each change triggers a rollout. Run `kubectl kustomize examples/kustomize` from the repository root to inspect the result. With stable external names, arrange a restart when contents change.

### Raw TOML escape hatch

Existing values still work. Pass literal TOML as the `config` string or as a filename’s value in `rules`. Raw and structured files can coexist. Values are never evaluated as Helm templates. Inline `[[rules]]` in the main file replace directory rules, and `MOTTE_RULES` overrides both sources with a JSON array.

## Operations

Motte has no Kubernetes API dependency. Pods default to `serviceAccount.automount: false` and run as a non-root user with a read-only root filesystem.

Use `deploymentAnnotations` for controllers that watch Deployments and `podAnnotations` for metadata on each pod. Quote annotation values as strings. The chart reserves the pod annotation `checksum/config` to trigger rollouts.

```yaml
deploymentAnnotations:
  reloader.stakater.com/auto: "true"
```

The state directory `/var/lib/motte` stores rule grace timers and webhook receipts. By default it uses an `emptyDir`, which survives a container restart but is lost when the pod is replaced. Set `persistence.existingClaim` to an existing writable persistent volume claim to preserve state across pod replacement. The volume must support access by group 65532. Losing state can restart the grace period and lose webhook receipts. Dry runs leave state untouched.

Enable `monitoring.serviceMonitor.enabled` when the Prometheus Operator CRD is installed. The default image is `ghcr.io/zariel/motte:v<appVersion>`. Override `image.repository` or `image.tag` when needed.
