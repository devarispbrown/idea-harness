package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"github.com/devarispbrown/idea-harness/internal/config"
)

// patchAutopilotYAML turns autopilot on in a harness.yaml by editing the
// document, not by writing every default back: it sets the keys of the
// `autopilot` block that are not there yet (enabled is always set) and
// `budget.default_initiative_usd` when no cap is set. Everything else in the
// file, comments included, stays where it is. The result is validated as Load
// would and written to a temp file that is renamed over the original, so a
// crash never leaves a half-written config.
func patchAutopilotYAML(path string) error {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var doc yaml.Node
	if len(bytes.TrimSpace(data)) > 0 {
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return fmt.Errorf("%s does not parse: %w", path, err)
		}
	}
	if doc.Kind == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return fmt.Errorf("%s is not a mapping", path)
	}
	d := config.NewProjectAutopilot()

	ap := mapChild(root, "autopilot")
	setScalar(ap, "enabled", "true", "!!bool", true)
	setScalar(ap, "auto_merge", "true", "!!bool", false)
	setScalar(ap, "max_rounds_per_task", fmt.Sprint(d.MaxRoundsPerTask), "!!int", false)
	setScalar(ap, "max_release_minutes", fmt.Sprint(d.MaxReleaseMinutes), "!!int", false)
	setScalar(ap, "max_parallel_tasks", fmt.Sprint(d.MaxParallelTasks), "!!int", false)

	budget := mapChild(root, "budget")
	setScalar(budget, "default_initiative_usd", fmt.Sprint(config.InitDefaultInitiativeUSD), "!!int", false)

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	if err := config.ValidateHarnessYAML(buf.Bytes()); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".harness-*.yaml")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// mapChild returns the mapping under key, creating it (or replacing an empty
// `key:` value) when it is not one.
func mapChild(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			if v := m.Content[i+1]; v.Kind == yaml.MappingNode {
				return v
			}
			m.Content[i+1] = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			return m.Content[i+1]
		}
	}
	v := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, v)
	return v
}

// setScalar sets key to value in a mapping: always when force is set, otherwise
// only when the key is absent or empty (0, null), so a value a person
// chose is kept.
func setScalar(m *yaml.Node, key, value, tag string, force bool) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value != key {
			continue
		}
		v := m.Content[i+1]
		if force || v.Kind != yaml.ScalarNode || v.Tag == "!!null" || v.Value == "" || v.Value == "0" {
			v.Kind, v.Tag, v.Value = yaml.ScalarNode, tag, value
		}
		return
	}
	m.Content = append(m.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: value})
}
