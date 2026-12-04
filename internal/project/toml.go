package project

import (
	"bytes"
	"fmt"
	"slices"
	"strings"

	"github.com/joaomnuno/coolship/internal/config"
	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

type tomlEdit struct {
	start, end int
	text       string
}

func applyTOMLEdits(data []byte, edits []tomlEdit) []byte {
	slices.SortStableFunc(edits, func(a, b tomlEdit) int { return a.start - b.start })
	result := make([]byte, 0, len(data))
	offset := 0
	for _, edit := range edits {
		result = append(result, data[offset:edit.start]...)
		result = append(result, edit.text...)
		offset = edit.end
	}
	return append(result, data[offset:]...)
}

func tomlKey(node *unstable.Node) []string {
	var key []string
	for parts := node.Key(); parts.Next(); {
		key = append(key, string(parts.Node().Data))
	}
	return key
}

func hasTOMLPrefix(key, prefix []string) bool {
	return len(key) >= len(prefix) && slices.Equal(key[:len(prefix)], prefix)
}

func endOf(raw unstable.Range) int {
	return int(raw.Offset) + int(raw.Length)
}

func lineEnd(data []byte, offset int) int {
	if n := bytes.IndexByte(data[offset:], '\n'); n >= 0 {
		return offset + n + 1
	}
	return len(data)
}

func removeTOMLLine(data []byte, start, end int) tomlEdit {
	lineStart := bytes.LastIndexByte(data[:start], '\n') + 1
	lineEnd := lineEnd(data, end)
	if comment := bytes.IndexByte(data[end:lineEnd], '#'); comment >= 0 {
		return tomlEdit{start: start, end: end + comment}
	}
	return tomlEdit{start: lineStart, end: lineEnd}
}

func removeTOMLPath(data []byte, path []string) ([]byte, error) {
	parser := unstable.Parser{KeepComments: true}
	parser.Reset(data)
	var edits []tomlEdit
	var table []string
	for parser.NextExpression() {
		node := parser.Expression()
		switch node.Kind {
		case unstable.Table:
			table = tomlKey(node)
			if hasTOMLPrefix(table, path) {
				keys := node.Key()
				var last int
				for keys.Next() {
					last = endOf(keys.Node().Raw)
				}
				start := int(node.Child().Raw.Offset)
				end := last + bytes.IndexByte(data[last:], ']') + 1
				start = bytes.LastIndexByte(data[:start], '[')
				edits = append(edits, removeTOMLLine(data, start, end))
			}
		case unstable.KeyValue:
			key := append(slices.Clone(table), tomlKey(node)...)
			if hasTOMLPrefix(key, path) {
				edit := removeTOMLLine(data, int(node.Raw.Offset), endOf(node.Raw))
				edit.text = inlineComments(node.Value())
				edits = append(edits, edit)
			} else if hasTOMLPrefix(path, key) && node.Value().Kind == unstable.InlineTable {
				edits = append(edits, removeInlineTOMLPath(data, node.Value(), path[len(key):])...)
			}
		}
	}
	if parser.Error() != nil {
		return nil, fmt.Errorf("%w: cannot edit TOML", config.ErrInvalid)
	}
	return applyTOMLEdits(data, edits), nil
}

func removeInlineTOMLPath(data []byte, table *unstable.Node, path []string) []tomlEdit {
	var entries []*unstable.Node
	var removed []bool
	var edits []tomlEdit
	for children := table.Children(); children.Next(); {
		node := children.Node()
		if node.Kind != unstable.KeyValue {
			continue
		}
		key := tomlKey(node)
		entries = append(entries, node)
		removed = append(removed, hasTOMLPrefix(key, path))
		if len(key) < len(path) && hasTOMLPrefix(path, key) && node.Value().Kind == unstable.InlineTable {
			edits = append(edits, removeInlineTOMLPath(data, node.Value(), path[len(key):])...)
		}
	}
	var kept bool
	for index, node := range entries {
		start, end := int(node.Raw.Offset), endOf(node.Raw)
		if removed[index] {
			edits = append(edits, tomlEdit{start: start, end: end, text: inlineComments(node.Value())})
		}
		if index > 0 && (removed[index] || !kept) {
			edits = append(edits, inlineComma(data, endOf(entries[index-1].Raw), start)...)
		}
		if index == len(entries)-1 && removed[index] {
			edits = append(edits, inlineComma(data, end, len(data))...)
		}
		kept = kept || !removed[index]
	}
	return edits
}

func inlineComma(data []byte, start, end int) []tomlEdit {
	for offset := start; offset < end; offset++ {
		switch data[offset] {
		case '#':
			offset = lineEnd(data, offset) - 1
		case '}':
			return nil
		case ',':
			return []tomlEdit{{start: offset, end: offset + 1}}
		}
	}
	return nil
}

func inlineComments(table *unstable.Node) string {
	if table.Kind != unstable.InlineTable {
		return ""
	}
	var result strings.Builder
	for children := table.Children(); children.Next(); {
		node := children.Node()
		if node.Kind == unstable.KeyValue {
			result.WriteString(inlineComments(node.Value()))
			continue
		}
		if node.Kind == unstable.Comment {
			result.Write(node.Data)
			result.WriteByte('\n')
			for comments := node.Children(); comments.Next(); {
				result.Write(comments.Node().Data)
				result.WriteByte('\n')
			}
		}
	}
	if result.Len() == 0 {
		return ""
	}
	return "\n" + result.String()
}

func hasTOMLComments(data []byte) bool {
	// With the last binding removed, the only possible remaining string
	// values are absent, so a comment marker belongs to a comment.
	return strings.ContainsRune(string(data), '#')
}

func checkTOMLEdit(data []byte, expected config.Config) error {
	result, err := config.Parse(data)
	if err != nil {
		return err
	}
	if !config.Equal(result, expected) {
		return fmt.Errorf("%w: the edit would change unrelated project settings", config.ErrInvalid)
	}
	return nil
}

type tomlField struct {
	name, value string
}

func bindingFields(binding config.Binding) ([]tomlField, error) {
	data, err := toml.Marshal(binding)
	if err != nil {
		return nil, fmt.Errorf("encode binding: %w", err)
	}
	var parser unstable.Parser
	parser.Reset(data)
	var fields []tomlField
	for parser.NextExpression() {
		node := parser.Expression()
		fields = append(fields, tomlField{tomlKey(node)[0], string(parser.Raw(node.Value().Raw))})
	}
	return fields, parser.Error()
}

func editTOMLBinding(data []byte, path []string, original, proposed config.Binding) ([]byte, error) {
	oldFields, err := bindingFields(original)
	if err != nil {
		return nil, err
	}
	newFields, err := bindingFields(proposed)
	if err != nil {
		return nil, err
	}
	oldValues := make(map[string]string, len(oldFields))
	for _, field := range oldFields {
		oldValues[field.name] = field.value
	}
	for _, field := range newFields {
		if oldValues[field.name] != field.value {
			data, err = writeTOMLField(data, path, field)
			if err != nil {
				return nil, err
			}
		}
		delete(oldValues, field.name)
	}
	for _, field := range oldFields {
		if _, removed := oldValues[field.name]; removed {
			data, err = removeTOMLPath(data, append(slices.Clone(path), field.name))
			if err != nil {
				return nil, err
			}
		}
	}
	return data, nil
}

func writeTOMLField(data []byte, path []string, field tomlField) ([]byte, error) {
	desired := append(slices.Clone(path), field.name)
	newline := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		newline = "\r\n"
	}
	var parser unstable.Parser
	parser.Reset(data)
	var table []string
	var insertion *tomlEdit
	for parser.NextExpression() {
		node := parser.Expression()
		switch node.Kind {
		case unstable.Table:
			table = tomlKey(node)
			if slices.Equal(table, path) {
				offset := lineEnd(data, int(node.Child().Raw.Offset))
				insertion = lineInsertion(data, offset, field.name+" = "+field.value, newline)
			}
		case unstable.KeyValue:
			key := append(slices.Clone(table), tomlKey(node)...)
			if slices.Equal(key, desired) {
				raw := node.Value().Raw
				return applyTOMLEdits(data, []tomlEdit{{start: int(raw.Offset), end: endOf(raw), text: field.value}}), nil
			}
			if hasTOMLPrefix(desired, key) && node.Value().Kind == unstable.InlineTable {
				edition := writeInlineTOMLField(node.Value(), desired[len(key):], field.value)
				return applyTOMLEdits(data, []tomlEdit{edition}), nil
			}
			if hasTOMLPrefix(key, path) && hasTOMLPrefix(path, table) {
				offset := lineEnd(data, endOf(node.Raw))
				insertion = lineInsertion(data, offset, strings.Join(desired[len(table):], ".")+" = "+field.value, newline)
			}
		}
	}
	if parser.Error() != nil {
		return nil, fmt.Errorf("%w: cannot edit TOML", config.ErrInvalid)
	}
	if insertion == nil {
		insertion = lineInsertion(data, len(data), newline+"["+strings.Join(path, ".")+"]"+newline+field.name+" = "+field.value, newline)
	}
	return applyTOMLEdits(data, []tomlEdit{*insertion}), nil
}

func lineInsertion(data []byte, offset int, line, newline string) *tomlEdit {
	if offset > 0 && data[offset-1] != '\n' {
		line = newline + line
	}
	return &tomlEdit{start: offset, end: offset, text: line + newline}
}

func writeInlineTOMLField(table *unstable.Node, path []string, value string) tomlEdit {
	for children := table.Children(); children.Next(); {
		node := children.Node()
		key := tomlKey(node)
		if slices.Equal(key, path) {
			raw := node.Value().Raw
			return tomlEdit{start: int(raw.Offset), end: endOf(raw), text: value}
		}
		if hasTOMLPrefix(path, key) && node.Value().Kind == unstable.InlineTable {
			return writeInlineTOMLField(node.Value(), path[len(key):], value)
		}
	}
	offset := endOf(table.Raw)
	assignment := strings.Join(path, ".") + " = " + value
	if table.Child() != nil {
		assignment += ", "
	}
	return tomlEdit{start: offset, end: offset, text: assignment}
}
