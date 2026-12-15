package agentproviders

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"gopkg.in/yaml.v3"
)

var errInvalidYAMLConfig = errors.New("AGENT_CONFIG_INVALID")

func splitMCodeModel(ref string) (provider, model string) {
	rest, ok := strings.CutPrefix(ref, "custom_provider:")
	if !ok {
		return "", ""
	}
	provider, model, _ = strings.Cut(rest, "/")
	if model == "" {
		return "", ""
	}
	return provider, model
}

func mcodeProviderDisabled(values map[string]any, provider string) bool {
	raw := valueAt(values, []string{"custom_provider", provider, "enabled"})
	if raw == nil {
		return false
	}
	var enabled bool
	return json.Unmarshal(raw, &enabled) == nil && !enabled
}

func parseYAMLDocument(data []byte) (*yaml.Node, error) {
	if len(data) > maxFileSize {
		return nil, errInvalidYAMLConfig
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	err := decoder.Decode(&doc)
	if err == io.EOF {
		header := strings.TrimSpace(strings.TrimPrefix(string(data), "\uFEFF"))
		return &yaml.Node{
			Kind: yaml.DocumentNode, HeadComment: header,
			Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}},
		}, nil
	}
	if err != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode ||
		decoder.Decode(new(yaml.Node)) != io.EOF || !validYAMLNode(doc.Content[0]) {
		return nil, errInvalidYAMLConfig
	}
	return &doc, nil
}

func validYAMLNode(node *yaml.Node) bool {
	if node.Kind == yaml.AliasNode || node.Anchor != "" {
		return false
	}
	if node.Kind == yaml.MappingNode {
		seen := make(map[string]bool, len(node.Content)/2)
		for i := 0; i < len(node.Content); i += 2 {
			key := node.Content[i]
			if key.Kind != yaml.ScalarNode || key.ShortTag() != "!!str" || seen[key.Value] {
				return false
			}
			seen[key.Value] = true
		}
	}
	for _, child := range node.Content {
		if !validYAMLNode(child) {
			return false
		}
	}
	return true
}

func yamlDocument(data []byte) (map[string]any, error) {
	doc, err := parseYAMLDocument(data)
	if err != nil {
		return nil, err
	}
	var values map[string]any
	if err := doc.Decode(&values); err != nil {
		return nil, errInvalidYAMLConfig
	}
	return values, nil
}

func patchYAML(data []byte, path []string, next json.RawMessage) ([]byte, error) {
	if len(path) == 0 {
		return nil, errInvalidYAMLConfig
	}
	doc, err := parseYAMLDocument(data)
	if err != nil {
		return nil, err
	}
	mapping := doc.Content[0]
	for _, key := range path[:len(path)-1] {
		index := yamlKeyIndex(mapping, key)
		if index == -1 {
			if next == nil {
				return data, nil
			}
			mapping.Content = append(mapping.Content, yamlString(key), &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"})
			index = len(mapping.Content) - 2
		}
		mapping = mapping.Content[index+1]
		if mapping.Kind != yaml.MappingNode {
			return nil, errInvalidYAMLConfig
		}
	}
	key := path[len(path)-1]
	index := yamlKeyIndex(mapping, key)
	if next == nil {
		if index == -1 {
			return data, nil
		}
		keyNode, valueNode := mapping.Content[index], mapping.Content[index+1]
		if comment := joinYAMLComments(keyNode.HeadComment, valueNode.FootComment, keyNode.FootComment); comment != "" {
			if index+2 < len(mapping.Content) {
				following := mapping.Content[index+2]
				following.HeadComment = joinYAMLComments(comment, following.HeadComment)
			} else {
				mapping.FootComment = joinYAMLComments(comment, mapping.FootComment)
			}
		}
		mapping.Content = append(mapping.Content[:index], mapping.Content[index+2:]...)
	} else {
		var value any
		var node yaml.Node
		if json.Unmarshal(next, &value) != nil || node.Encode(value) != nil {
			return nil, errInvalidYAMLConfig
		}
		if index == -1 {
			mapping.Content = append(mapping.Content, yamlString(key), &node)
		} else {
			previous := mapping.Content[index+1]
			node.HeadComment, node.LineComment, node.FootComment = previous.HeadComment, previous.LineComment, previous.FootComment
			mapping.Content[index+1] = &node
		}
	}
	var buf bytes.Buffer
	encoder := yaml.NewEncoder(&buf)
	encoder.SetIndent(2)
	if err := encoder.Encode(doc); err != nil {
		return nil, errInvalidYAMLConfig
	}
	return buf.Bytes(), nil
}

func joinYAMLComments(comments ...string) string {
	return strings.Trim(strings.Join(comments, "\n"), "\n")
}

func yamlKeyIndex(mapping *yaml.Node, key string) int {
	for i := 0; i < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return i
		}
	}
	return -1
}

func yamlString(value string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
}
