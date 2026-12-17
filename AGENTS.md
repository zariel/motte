# Motte

- Use `jj` and keep each commit to one logical change. Give each subagent its own workspace.
- Miru owns playback history and user identity. Check upstream for missing signals before adding backend-specific logic.
- Each TOML file can contain multiple `[[rules]]`. Keep scope and action in the rule and preserve timers when rules move between files.
- Keep dry run on by default. Skip deletion when history or identity is uncertain. Test writes against simulated APIs.
- For Go changes, run `go vet ./...` and `go test -race ./...`. For chart changes, run `helm lint --strict charts/motte -f examples/values.yaml`.
