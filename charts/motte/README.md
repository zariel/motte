# motte

This chart deploys one motte instance. Upgrades use the Recreate strategy to prevent overlapping cleanup workers during a normal rollout. Kubernetes cannot guarantee exclusive execution during a node partition, so avoid running multiple releases against the same media.

Set `MOTTE_MIRU_URL` and `MOTTE_MIRU_API_KEY` through `env`. Movie rules also need `MOTTE_RADARR_URL` and `MOTTE_RADARR_API_KEY`. Show and episode rules need `MOTTE_SONARR_URL` and `MOTTE_SONARR_API_KEY`. Webhook rules need `MOTTE_WEBHOOK_URL`. Use `valueFrom.secretKeyRef` for API keys and other secrets. `envFrom` also accepts Kubernetes Secret and ConfigMap references. Motte defaults to dry run mode. Set `MOTTE_DRY_RUN` explicitly when changing that behavior.

The state directory `/var/lib/motte` stores rule grace timers and webhook receipts. By default it uses an `emptyDir`, which survives a container restart but is lost when the pod is replaced. Set `persistence.existingClaim` to an existing writable persistent volume claim to preserve state across pod replacement. The volume must support access by group 65532. Losing state can restart the grace period and lose webhook receipts. Dry runs leave state untouched.

Set `config` to TOML text to mount `/etc/motte/motte.toml`. Set `rules` to a map of `.toml` filenames to file contents to mount them under `/etc/motte/rules.d`. Each file can contain multiple `[[rules]]` entries. Rule names must be unique across the files. Inline rules in `config` replace the mounted directory rules. The `MOTTE_RULES` environment variable takes a JSON array of rule objects and overrides both sources. Changes to either configuration or rules restart the pod. Enable `monitoring.serviceMonitor.enabled` when the Prometheus Operator CRD is installed.

The default image is `ghcr.io/zariel/motte:v<appVersion>`. Override `image.repository` or `image.tag` when needed.
