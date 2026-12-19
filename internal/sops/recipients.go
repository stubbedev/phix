package sops

import (
	"bytes"
	"fmt"

	"go.yaml.in/yaml/v3"
)

const (
	yamlIndent    = 2
	yamlStringTag = "!!str"
	keyRules      = "creation_rules"
	keyKeyGroups  = "key_groups"
	keyAge        = "age"
)

func AddRecipient(doc []byte, pubkey, name string) ([]byte, bool, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(doc, &root); err != nil {
		return nil, false, fmt.Errorf("parsing %s: %w", ConfigFile, err)
	}
	lists, err := ageLists(&root)
	if err != nil {
		return nil, false, err
	}
	for _, list := range lists {
		for _, item := range list.Content {
			if item.Value == pubkey {
				return nil, false, nil
			}
		}
	}
	for _, list := range lists {
		list.Style &^= yaml.FlowStyle
		list.Content = append(list.Content, &yaml.Node{
			Kind:        yaml.ScalarNode,
			Tag:         yamlStringTag,
			Value:       pubkey,
			LineComment: name,
		})
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(yamlIndent)
	if err := enc.Encode(&root); err != nil {
		return nil, false, fmt.Errorf("encoding %s: %w", ConfigFile, err)
	}
	if err := enc.Close(); err != nil {
		return nil, false, fmt.Errorf("encoding %s: %w", ConfigFile, err)
	}
	return out.Bytes(), true, nil
}

func ageLists(root *yaml.Node) ([]*yaml.Node, error) {
	if root.Kind != yaml.DocumentNode || len(root.Content) != 1 {
		return nil, fmt.Errorf("%s is not a single YAML document", ConfigFile)
	}
	rules := mappingValue(root.Content[0], keyRules)
	if rules == nil || rules.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("%s has no %s list", ConfigFile, keyRules)
	}
	var lists []*yaml.Node
	for _, rule := range rules.Content {
		groups := mappingValue(rule, keyKeyGroups)
		if groups == nil {
			continue
		}
		if groups.Kind != yaml.SequenceNode {
			return nil, fmt.Errorf("%s: %s is not a list", ConfigFile, keyKeyGroups)
		}
		for _, group := range groups.Content {
			age := mappingValue(group, keyAge)
			if age == nil {
				continue
			}
			if age.Kind != yaml.SequenceNode {
				return nil, fmt.Errorf("%s: a key group's %s entry is not a list", ConfigFile, keyAge)
			}
			lists = append(lists, age)
		}
	}
	if len(lists) == 0 {
		return nil, fmt.Errorf("%s has no %s[].%s[].%s list", ConfigFile, keyRules, keyKeyGroups, keyAge)
	}
	return lists, nil
}

func mappingValue(n *yaml.Node, key string) *yaml.Node {
	if n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}
