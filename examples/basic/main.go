// Run: go run ./examples/basic
package main

import (
	"context"
	"fmt"

	ptp "github.com/purujawa06-bot/PuruToolsParser"
)

func main() {
	tools := []ptp.Tool{{
		Name:        "get_weather",
		Description: "Current weather for a city",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"city": map[string]any{"type": "string"},
				"days": map[string]any{"type": "integer", "minimum": 1.0, "maximum": 7.0},
			},
			"required": []any{"city"},
		},
	}}

	engine := ptp.NewEngine(tools) // Puru first, MorphXML as fallback
	fmt.Println(engine.SystemPrompt()[:60], "...")

	// Pretend LLM: first reply has a typo'd tool name, second is correct.
	replies := []string{
		`<puru_call name="get_wether"><puru_arg name="city">Jakarta</puru_arg></puru_call>`,
		`<puru_call name="get_weather"><puru_arg name="city">Jakarta</puru_arg><puru_arg name="days">3</puru_arg></puru_call>`,
	}
	i := 0
	gen := func(ctx context.Context, req ptp.RetryRequest) (string, error) {
		if req.Feedback != "" {
			fmt.Println("--- feedback sent to model ---\n" + req.Feedback + "\n------------------------------")
		}
		r := replies[i]
		i++
		return r, nil
	}

	out, err := engine.Run(context.Background(), gen)
	if err != nil {
		panic(err)
	}
	for _, c := range out.Result.Calls {
		fmt.Printf("call %s(%s) after %d attempt(s)\n", c.Name, c.InputJSON(), out.Attempts)
	}
}
