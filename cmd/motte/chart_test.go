package main

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

type chartObject struct {
	Kind     string `yaml:"kind"`
	Metadata struct {
		Name        string            `yaml:"name"`
		Annotations map[string]string `yaml:"annotations"`
	} `yaml:"metadata"`
	Data map[string]string `yaml:"data"`
	Spec struct {
		Template struct {
			Metadata struct {
				Annotations map[string]string `yaml:"annotations"`
			} `yaml:"metadata"`
			Spec struct {
				Automount *bool `yaml:"automountServiceAccountToken"`
				Volumes   []struct {
					Name      string `yaml:"name"`
					ConfigMap struct {
						Name  string                       `yaml:"name"`
						Items []struct{ Key, Path string } `yaml:"items"`
					} `yaml:"configMap"`
				} `yaml:"volumes"`
				Containers []struct {
					VolumeMounts []struct {
						Name      string `yaml:"name"`
						MountPath string `yaml:"mountPath"`
						SubPath   string `yaml:"subPath"`
					} `yaml:"volumeMounts"`
				} `yaml:"containers"`
			} `yaml:"spec"`
		} `yaml:"template"`
	} `yaml:"spec"`
}

func renderChart(t *testing.T, values string, wantError bool) []chartObject {
	t.Helper()
	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm not installed")
	}
	cmd := exec.Command(helm, "template", "test", "../../charts/motte", "-f", "-")
	cmd.Stdin = strings.NewReader(values)
	output, err := cmd.CombinedOutput()
	if wantError {
		if err == nil {
			t.Fatalf("accepted invalid values:\n%s", values)
		}
		return nil
	}
	if err != nil {
		t.Fatalf("helm: %v\n%s", err, output)
	}
	decoder := yaml.NewDecoder(bytes.NewReader(output))
	var objects []chartObject
	for {
		var object chartObject
		err := decoder.Decode(&object)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		objects = append(objects, object)
	}
	return objects
}

func loadChart(t *testing.T, objects []chartObject, external map[string]map[string]string) *service {
	t.Helper()
	sources := map[string]map[string]string{}
	for name, data := range external {
		sources[name] = data
	}
	var deployment chartObject
	for _, o := range objects {
		switch o.Kind {
		case "ConfigMap":
			if _, exists := sources[o.Metadata.Name]; exists {
				t.Fatalf("duplicate ConfigMap %s", o.Metadata.Name)
			}
			sources[o.Metadata.Name] = o.Data
		case "Deployment":
			deployment = o
		}
	}
	pod := deployment.Spec.Template.Spec
	if len(pod.Containers) != 1 {
		t.Fatal("expected one worker")
	}
	// Resolve the actual volume projections. Reading the rendered ConfigMap
	// directly would miss wrong keys, paths or volume references.
	volumes := map[string]map[string]string{}
	for _, v := range pod.Volumes {
		ref := v.ConfigMap
		if ref.Name == "" {
			continue
		}
		data, ok := sources[ref.Name]
		if !ok {
			t.Fatalf("missing ConfigMap %q", ref.Name)
		}
		files := data
		if len(ref.Items) > 0 {
			files = map[string]string{}
			for _, item := range ref.Items {
				value, ok := data[item.Key]
				if !ok {
					t.Fatalf("missing key %s", item.Key)
				}
				files[item.Path] = value
			}
		}
		volumes[v.Name] = files
	}

	dir := configEnvironment(t, "")
	t.Setenv("MOTTE_MIRU_API_KEY", "key")
	t.Setenv("MOTTE_RADARR_API_KEY", "key")
	for _, mount := range pod.Containers[0].VolumeMounts {
		files := volumes[mount.Name]
		switch mount.MountPath {
		case "/etc/motte/motte.toml":
			if err := os.WriteFile(os.Getenv("MOTTE_CONFIG"), []byte(files[mount.SubPath]), 0600); err != nil {
				t.Fatal(err)
			}
		case "/etc/motte/rules.d":
			for name, value := range files {
				writeRuleFile(t, dir, name, value)
			}
		}
	}

	s, err := load()
	if err != nil {
		t.Fatalf("load rendered configuration: %v", err)
	}
	return s
}

const chartConfig = `miru_url: https://miru.example
  radarr_url: https://radarr.example
  dry_run: false`

func TestChartRenderedConfiguration(t *testing.T) {
	// Missing false values would silently turn dry run back on or enable
	// a disabled rule. A malformed multiline expression must also fail here.
	for _, tc := range []struct{ name, values, rule string }{
		{"typed list", `config:
  ` + chartConfig + `
rules:
  - name: typed
    scope: movie
    action: delete
    when: |-
      title == "Example" &&
      monitored == false
    enabled: true
  - name: disabled
    scope: movie
    action: delete
    when: "true"
    enabled: false
`, "typed"},
		{"grouped", `config:
  ` + chartConfig + `
rules:
  custom.toml:
    - name: grouped
      scope: movie
      action: delete
      when: 'title == "Example"'
`, "grouped"},
		{"raw", `config: |-
  miru_url = "https://miru.example"
  radarr_url = "https://radarr.example"
  dry_run = false
rules:
  custom.toml: |-
    [[rules]]
    name = "raw"
    scope = "movie"
    action = "delete"
    when = 'title == "Example"'
`, "raw"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			objects := renderChart(t, tc.values, false)
			if tc.name == "typed list" {
				found := false
				for _, o := range objects {
					if o.Kind == "ConfigMap" {
						_, found = o.Data["rules.toml"]
					}
				}
				if !found {
					t.Fatal("rules list not rendered as rules.toml")
				}
			}
			s := loadChart(t, objects, nil)
			if s.dryRun || len(s.rules["movie"]) != 1 || s.rules["movie"][0].name != tc.rule {
				t.Fatalf("unexpected rules or dry run: %+v", s)
			}
			result, _, err := s.rules["movie"][0].program.Eval(map[string]any{"title": "Example", "monitored": false})
			if err != nil || result.Value() != true {
				t.Fatalf("CEL: %v, %v", result, err)
			}
			result, _, err = s.rules["movie"][0].program.Eval(map[string]any{"title": "Other", "monitored": false})
			if err != nil || result.Value() != false {
				t.Fatalf("unexpected match: %v, %v", result, err)
			}
			if tc.name == "typed list" {
				result, _, err = s.rules["movie"][0].program.Eval(map[string]any{"title": "Example", "monitored": true})
				if err != nil || result.Value() != false {
					t.Fatalf("lost second CEL line: %v, %v", result, err)
				}
			}
		})
	}
}

func TestChartRejectsInvalidValues(t *testing.T) {
	for _, values := range []string{
		"config: {dry_run: false}\nexistingConfigMap: {name: external, key: motte.toml}\n",
		"rules: {a.toml: 'raw'}\nexistingRulesConfigMap: {name: external}\n",
		"existingConfigMap: {name: shared}\nexistingRulesConfigMap: {name: shared, keys: [motte.toml]}",
		"existingConfigMap: {name: test-motte}\nrules: {a.toml: raw}",
		"rules: {a.toml: []}",
		"podAnnotations: {checksum/config: override}",
		"deploymentAnnotations: {reloader.stakater.com/auto: true}",
		"rules: {bad.cel: 'true'}\n",
		"config: {dry_run: 'false'}\n",
		"existingConfigMap: {name: shared}\nexistingRulesConfigMap: {name: shared}\n",
		"rules: [{name: bad, scope: unknown, action: delete, when: 'true'}]\n",
	} {
		t.Run(values, func(t *testing.T) { renderChart(t, values, true) })
	}
}

func TestChartExternalConfigMaps(t *testing.T) {
	const configText = `miru_url = "https://miru.example"
radarr_url = "https://radarr.example"
dry_run = false`
	external := map[string]map[string]string{
		"external-config": {"motte.toml": configText},
		"external-rules":  {"a.toml": "[[rules]]\nname = \"external\"\nscope = \"movie\"\naction = \"delete\"\nwhen = \"true\"\n"},
	}
	external["shared"] = map[string]string{"main": configText, "chosen.toml": external["external-rules"]["a.toml"], "ignored.toml": "invalid TOML"}
	cases := []struct{ name, values string }{
		{"shared map", `existingConfigMap: {name: shared, key: main}
existingRulesConfigMap: {name: shared, keys: [chosen.toml]}`},
		{"both external", `existingConfigMap: {name: external-config}
existingRulesConfigMap: {name: external-rules, keys: [a.toml]}
`},
		{"external rules", `config:
  ` + chartConfig + `
existingRulesConfigMap: {name: external-rules}
`},
		{"external config", `existingConfigMap: {name: external-config}
rules:
  - name: external
    scope: movie
    action: delete
    when: "true"
`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := loadChart(t, renderChart(t, tc.values, false), external)
			if s.dryRun || len(s.rules["movie"]) != 1 || s.rules["movie"][0].name != "external" {
				t.Fatalf("unexpected config: %+v", s)
			}
		})
	}
}

func TestChartServiceAccountToken(t *testing.T) {
	// Omitting the field would allow Kubernetes to mount a token by default.
	for values, want := range map[string]bool{"{}": false, "serviceAccount: {automount: true}": true} {
		var got *bool
		for _, o := range renderChart(t, values, false) {
			if o.Kind == "Deployment" {
				got = o.Spec.Template.Spec.Automount
			}
		}
		if got == nil || *got != want {
			t.Errorf("expected explicit automountServiceAccountToken=%t for %s", want, values)
		}
	}
}

func TestChartAnnotations(t *testing.T) {
	// Reloader watches the Deployment. Pod metadata must coexist with the
	// generated checksum so changing settings still rolls the worker.
	const values = `deploymentAnnotations:
  reloader.stakater.com/auto: "true"
podAnnotations:
  example.org/pod: "worker"
`
	var previous string
	for _, config := range []string{"", "config: {dry_run: true}", "config: {dry_run: false}"} {
		var deployment, pod map[string]string
		for _, o := range renderChart(t, values+config, false) {
			if o.Kind == "Deployment" {
				deployment = o.Metadata.Annotations
				pod = o.Spec.Template.Metadata.Annotations
			}
		}
		const reloader = "reloader.stakater.com/auto"
		if deployment[reloader] != "true" || pod[reloader] != "" || pod["example.org/pod"] != "worker" || deployment["example.org/pod"] != "" {
			t.Fatalf("unexpected deployment %v or pod %v annotations", deployment, pod)
		}
		checksum := pod["checksum/config"]
		if config != "" && (checksum == "" || checksum == previous) {
			t.Fatalf("configuration change did not update checksum for %q", config)
		}
		previous = checksum
	}
}
