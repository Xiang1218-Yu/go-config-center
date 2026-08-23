package api

import (
	"fmt"
	"sort"

	"config-center/pkg/types"
	"gopkg.in/yaml.v3"
)

// toYAML renders a config map as a YAML key→value document sorted by key, so
// callers asking for ?format=yaml get a stable, diffable view. Values are
// emitted as plain strings regardless of their stored Format — the format
// field only describes the original encoding of the payload.
func toYAML(configs map[string]types.ConfigValue) (string, error) {
	keys := make([]string, 0, len(configs))
	for k := range configs {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	node := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for _, k := range keys {
		kn := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k}
		vn := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: configs[k].Value}
		node.Content = append(node.Content, kn, vn)
	}
	out, err := yaml.Marshal(node)
	if err != nil {
		return "", fmt.Errorf("marshal yaml: %w", err)
	}
	return string(out), nil
}
