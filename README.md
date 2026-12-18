# Motte

Motte uses [Miru](https://github.com/hononeko/miru) playback history to decide when to remove media through Radarr and Sonarr. Each TOML rule specifies a media scope, an action and a boolean [CEL](https://cel.dev/) expression. Webhook rules can hand the decision to another service.

**Dry run is on by default.** It logs matches to stderr without sending webhooks, deleting media or starting grace timers. Review the matches before enabling live actions. Anyone who can change a rule can authorize a deletion in live mode.

## Try a scan

From the repository root with Go 1.27, supply `MOTTE_MIRU_API_KEY`, `MOTTE_RADARR_API_KEY` and `MOTTE_SONARR_API_KEY` through your environment. Use an admin API key for Miru so the scan can see the merged user list and all relevant libraries. Adjust the service URLs in [examples/motte.toml](examples/motte.toml) or override them with environment variables.

```sh
export MOTTE_CONFIG=examples/motte.toml
go run ./cmd/motte -check
go run ./cmd/motte -once
```

`-check` validates configuration and compiles the rules offline. `-once` runs a scan with the configured dry-run setting. Without flags, Motte scans at startup and waits for the configured interval after each scan. Restart to load changes.

The [sample rules](examples/rules.d) use Miru's optional Seerr integration. They skip items whose requesters cannot be identified. To try a rule without Seerr, run the dry scan with this override. It only needs Miru and Radarr.

```sh
MOTTE_RULES='[{"name":"old-unplayed-movies","scope":"movie","action":"delete","when":"plays == 0 && age >= duration(\"4320h\")"}]' \
  go run ./cmd/motte -once
```

## Define rules

Put one or more `[[rules]]` entries in each `.toml` file in `rules_dir`. Motte combines entries across files. Each rule must have a nonblank `name` that is unique across all loaded rules, a `scope`, an `action` and a `when` expression that returns a boolean. The filename is only for organization.

Set `enabled = false` to skip a rule. Rules default to enabled. An optional `grace` field sets the waiting period for that rule using a Go duration string, such as `"168h"` for seven days. With no override, the rule uses the global `grace`.

| Scope | Action | Effect after grace |
| --- | --- | --- |
| `movie` | `delete` | Remove the Radarr movie entry and files, adding an import exclusion. |
| `show` | `delete` | Remove the entire Sonarr series and files, adding an import list exclusion. This can remove the entire series directory. |
| `movie` | `delete-file` | Remove only the selected Radarr movie file. |
| `episode` | `delete-file` | Remove only the selected Sonarr episode file. Skip files shared by multiple episodes. |
| `movie`, `show`, `episode` | `webhook` | POST a JSON event. |

File-only actions leave monitoring to Radarr or Sonarr, which may download replacements. Motte rejects incompatible scope and action pairs at startup. If both movie deletion modes match an item, Motte reports a conflict and skips it. Multiple rules requesting the same deletion cause one delete. A separate matching webhook rule can run alongside a deletion.

### What a rule sees

| CEL variable | Meaning |
| --- | --- |
| `title`, `guid` | Display title and canonical provider identifier. Movies use TMDB. Shows and episodes use their own TVDB IDs. |
| `size_bytes`, `monitored` | File size in bytes and the manager's monitoring flag. A show uses the sum of its tracked files. |
| `age` | Duration since the file was added, using the newest file for a show. |
| `ended` | Show rules only. Sonarr’s ended flag. A missing flag skips rules that need it. |
| `plays`, `idle` | Count of playback history records, including partial plays, and time since the latest stop. With zero plays, idle equals age. |
| `watched_idle` | Time since the most recent stop marked watched by Miru. Later partial plays do not reset it. Zero when nobody finished a play. |
| `viewers`, `watched_by` | Distinct Miru viewer IDs with any play and with at least one play marked watched, respectively. For shows, one watched episode qualifies. |
| `completed_by` | Show rules only. Viewers who each finished every episode with a file in Sonarr. Season and episode numbers must agree across servers. Specials and each episode in a shared file count separately. Incomplete episode identities or file coverage fail evaluation. |
| `has_availability`, `available_age` | Time since the latest Seerr availability reported by Miru across live copies. Miru may substitute the media update time when the download time is missing. If any request lacks a usable timestamp, availability status or identity, these return false and zero. |
| `requesters`, `request_age` | Distinct requester IDs and time since the latest request reported by Miru. Rules referencing either require matched requesters on every available target. All reported request statuses count. |

This rule matches if at least two people have watched an episode, the file is at least 90 days old and nobody has played it for 90 days.

```toml
[[rules]]
name = "watched-episodes"
scope = "episode"
action = "delete-file"
when = 'size(watched_by) >= 2 && age >= duration("2160h") && idle >= duration("2160h")'
```

Miru owns account links. Motte uses the canonical account ID for linked profiles and the media user ID otherwise. To exclude a specific requester, add `&& !("account-id" in requesters)` with their Miru ID. Motte stores no account mappings or playback history.

### What protects a title

Motte inventories only the managers required by the rules, including for webhooks. It resolves each provider ID and media type through Miru, then reads every page of history for each returned server and rating key. For shows, Motte looks up Sonarr’s TVDB ID and any TMDB and IMDb IDs. At least one must resolve, and all matches must agree on the server keys and their availability. Rules, webhooks and grace timers always use the show’s TVDB ID. Missing or ambiguous matches are skipped. If a resolved target returns HTTP 404 during request lookup, Motte skips the entire item, clears its timers and logs a `missing_target` warning. Check Miru’s library sync for stale keys. The scan depends on Miru's sync coverage, history retention and API visibility. A server or item absent from Miru cannot contribute plays.

For shows, Motte requires at least one available target. For each available target that supports child enumeration, it lists episodes and queries their exact keys in batches to avoid [a show filter limit](https://github.com/hononeko/miru/issues/496). If a supported listing fails, returns an empty list or reaches the 5,000-child cap, evaluation fails. Motte also queries each unavailable key directly for plays of episodes that have left the library. Plays can still be missing if Miru no longer associates those keys with the show.

For servers that explicitly lack episode listing, such as [Silo on Miru 2.7.0](https://github.com/hononeko/miru/issues/503), Motte pages through that server’s episode history once per scan. It groups plays by show key and checks exact former episode keys without double counting. If a page is incomplete or a play has no show key, evaluation fails for affected shows.

An active stream blocks the matching item. When an episode stream lacks a show key, Motte checks the episode’s details once per server and episode per scan. If the parent is still unknown, the stream blocks all shows on that server.

In live mode, each matching rule starts its own grace timer. A completed evaluation that no longer matches clears that timer. A failed evaluation preserves its timer and any webhook receipt. If a later action fails, earlier successful deliveries still count. Changing the rule's name, action or expression starts a fresh timer, as does replacing the media file. Moving a rule between files preserves its timer. The interval between scans counts toward grace, including downtime. Motte rechecks file identity and ownership just before deletion. The manager APIs cannot make the check and delete atomic. Keep only one worker active against a library.

GETs have a 30-second timeout and up to two retries with jitter for transient failures. Writes are never retried within a scan. If any inventory fails, the scan stops before taking action or changing local state. An interruption during cleanup can still lose checkpoints. The next scan reads inventory afresh. Webhook receivers should deduplicate on the stable event ID because delivery may have succeeded before a checkpoint was saved.

### Webhook body

```json
{
  "version": 1,
  "id": "opaque-event-id",
  "rule": "review-movies",
  "kind": "movie",
  "guid": "tmdb://603",
  "title": "The Matrix",
  "size_bytes": 8000000000,
  "added": "2025-01-01T00:00:00Z"
}
```

A 2xx response records delivery for the matching rule and file. Redirects are refused. The optional token is sent as a Bearer credential. The event contains no viewer identities or manager credentials.

## Configuration

The default file is `/etc/motte/motte.toml`. It can be absent. `MOTTE_CONFIG` selects an explicit file, which must exist. Every TOML field has an environment override named `MOTTE_` plus the uppercase field name, such as `MOTTE_DRY_RUN=false`.

| TOML field | Default or requirement |
| --- | --- |
| `miru_url`, `miru_api_key` | Required. Use the base URL without the API suffix. |
| `radarr_url`, `radarr_api_key` | Required for movies. |
| `sonarr_url`, `sonarr_api_key` | Required for shows and episodes. |
| `webhook_url`, `webhook_token` | Full destination URL required for webhook rules. Token optional. |
| `log_level` | Defaults to `"info"`. Set `MOTTE_LOG_LEVEL` or the TOML field to `debug`, `info`, `warn` or `error`. |
| `dry_run`, `interval`, `grace` | `true`, `"6h"`, `"720h"`. A grace of `"0s"` permits action on first match. |
| `rules_dir` | `/etc/motte/rules.d`. Load visible `*.toml` files. |
| `rules` | Optional inline `[[rules]]` entries in the main TOML configuration replace the directory rules. `MOTTE_RULES` takes a JSON array of rule objects and overrides both sources. |
| `state_file` | `/var/lib/motte/state.json`. Live mode needs a writable parent directory. |
| `listen` | `:8080` for HTTP probes and metrics. |

If you tried the unreleased `.cel` format, move each expression to a TOML rule's `when` field and set its `scope`, `action` and unique `name` explicitly. Replace any old environment override with a JSON array of rule objects. Migrated rules start fresh grace timers.

State schema version 1 stores a `matches` object keyed by a hash of the rule, source and file identity. Each value holds an RFC 3339 `since` timestamp and an optional `delivered` boolean. Unknown versions stop the scan. Losing state restarts grace and may repeat webhook events.

## Kubernetes and releases

Use [the Helm chart](charts/motte) with [example values](examples/values.yaml). Supply credentials in a Secret. Set `config` and `rules` as typed YAML values. The chart renders TOML and rolls the pod when it changes. Alternatively, reference existing ConfigMaps for either source. The [Flux example](examples/kustomize) uses Kustomize to generate versioned ConfigMaps. Set `persistence.existingClaim` to keep grace timers and receipts across pod replacements. The default volume is ephemeral.

```sh
helm upgrade --install motte oci://ghcr.io/zariel/charts/motte -f examples/values.yaml
```

`/livez` and `/readyz` report that the configured worker is running. To detect failed or delayed scans, monitor `motte_scans_total`, `motte_last_success_timestamp_seconds` and `motte_decisions_total` at `/metrics`. Alert on increases in `motte_decisions_total{outcome="conflict"}` to find incompatible deletion rules. Conflicts clear the affected item’s timers and log both rules without failing the scan. Enable `monitoring.serviceMonitor.enabled` for Prometheus Operator. Logs are JSON on stderr. Each scope logs its inventory size and decision counts at info level. Counts include per-rule outcomes, so they can exceed the item count. Set `MOTTE_LOG_LEVEL=debug` to see which titles were skipped as `unresolved` or `active` and which rules lacked a request identity (`no_request_identity`).

GitHub Actions tests Go, builds the image and lints the chart. Release Please opens a pull request on pushes to main using the GitHub App configured in the main-only `release-please` environment. Merging the release PR publishes the GitHub release. Its CI run pushes `ghcr.io/zariel/motte:vX.Y.Z` followed by the OCI chart at version `X.Y.Z`.
