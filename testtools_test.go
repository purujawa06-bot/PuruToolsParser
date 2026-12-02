package purutoolsparser

func testTools() []Tool {
	return []Tool{
		{Name: "write_file", Description: "Write a file", Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":    map[string]any{"type": "string"},
				"content": map[string]any{"type": "string"},
				"mode":    map[string]any{"type": "string", "enum": []any{"overwrite", "append"}},
			},
			"required": []any{"path", "content"},
		}},
		{Name: "search", Description: "Search", Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query": map[string]any{"type": "string"},
				"limit": map[string]any{"type": "integer", "minimum": 1.0, "maximum": 50.0},
				"exact": map[string]any{"type": "boolean"},
				"tags":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"opts":  map[string]any{"type": "object", "properties": map[string]any{"depth": map[string]any{"type": "number"}}},
			},
			"required": []any{"query"},
		}},
		{Name: "say", Description: "Say text", Schema: map[string]any{
			"type":       "object",
			"properties": map[string]any{"message": map[string]any{"type": "string"}},
			"required":   []any{"message"},
		}},
	}
}
