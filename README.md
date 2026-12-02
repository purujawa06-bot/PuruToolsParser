# PuruToolsParser

[![CI](https://github.com/purujawa06-bot/PuruToolsParser/actions/workflows/ci.yml/badge.svg)](https://github.com/purujawa06-bot/PuruToolsParser/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/purujawa06-bot/PuruToolsParser.svg)](https://pkg.go.dev/github.com/purujawa06-bot/PuruToolsParser)
[![Go](https://img.shields.io/badge/Go-1.22%2B-00ADD8?logo=go)](https://go.dev/)

PuruToolsParser is a dependency-free Go library for parsing tool calls from LLM text responses, including models that do not provide native function calling.

## Installation

```bash
go get github.com/purujawa06-bot/PuruToolsParser
```

## Components

| Component | Description |
|---|---|
| `NewMorphXML()` | Schema-aware parser for MorphXML-style `<tool><arg>value</arg></tool>` calls, with repair heuristics. |
| `NewPuru()` | Strict PuruParser protocol designed to reject hallucinated or malformed tool calls. |
| `NewEngine(tools)` | Parser chain with fallback and global retry when parsing fails. |

## Quick start

```go
tools := []ptp.Tool{{
    Name: "get_weather",
    Schema: map[string]any{
        "type": "object",
        "properties": map[string]any{
            "city": map[string]any{"type": "string"},
        },
        "required": []any{"city"},
    },
}}

engine := ptp.NewEngine(tools)
systemPrompt := engine.SystemPrompt()

out, err := engine.ParseWithRetry(ctx, firstModelReply,
    func(ctx context.Context, req ptp.RetryRequest) (string, error) {
        return callYourLLM(ctx, req.Feedback)
    })
if err != nil {
    // ptp.IsExhausted(err) reports that all retry attempts were used.
}
for _, call := range out.Result.Calls {
    run(call.Name, call.Input)
}
```

For parsing without retries, use `engine.Parse(text)`. You can also use a single parser directly with `ptp.NewPuru().Parse(text, tools)`.

## Features

- MorphXML parsing with depth-aware parsing, schema-aware tokenization, CDATA, coercion, and optional repair mode.
- Strict PuruParser protocol that accepts only registered tools and rejects unknown, duplicate, or missing arguments.
- Retry engine with parser fallback, correction feedback, configurable retries/backoff, and context cancellation.
- Ordered text/tool-call segments, JSON argument output, and tool-result formatting.

Not currently supported: streaming parsing (incremental chunk-by-chunk parsing) and JSON Schema `$ref`.

## Development

```bash
go test ./...
go vet ./...
go run ./examples/basic
```

## CI

GitHub Actions runs tests and `go vet` on Go 1.22, 1.23, and 1.24 for pushes and pull requests targeting `main`.

## License

No license file is included yet. Add a `LICENSE` file before distributing this package under an open-source license.


> Source archive has been extracted and verified by GitHub Actions.
