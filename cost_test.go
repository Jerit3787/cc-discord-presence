package main

import (
	"fmt"
	"math"
	"testing"
)

func assistantLine(id, model, usage string) string {
	return `{"type":"assistant","message":{"id":"` + id + `","model":"` + model + `","usage":` + usage + `}}`
}

func transcriptCost(t *testing.T, lines ...string) float64 {
	t.Helper()
	got := parseJSONLSession(writeTranscript(t, lines...), "")
	if got == nil {
		t.Fatal("parseJSONLSession() = nil")
	}
	return got.TotalCost
}

func checkCost(t *testing.T, name string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 0.000001 {
		t.Errorf("%s: cost = %v, want %v", name, got, want)
	}
}

// Claude Code writes one line per content block of a response (thinking, text,
// each tool call), and every line repeats the response's whole usage.
func TestCostCountsEachResponseOnce(t *testing.T) {
	usage := `{"input_tokens":1000000}`
	got := transcriptCost(t,
		assistantLine("msg_1", "claude-haiku-4-5", usage),
		assistantLine("msg_1", "claude-haiku-4-5", usage),
		assistantLine("msg_1", "claude-haiku-4-5", usage),
		assistantLine("msg_2", "claude-haiku-4-5", usage))

	checkCost(t, "two responses on four lines", got, 2.0)
}

// List prices from platform.claude.com/docs/en/about-claude/pricing.
func TestCostUsesEachModelsListPrice(t *testing.T) {
	// 1M each of input, output and cache read
	usage := `{"input_tokens":1000000,"output_tokens":1000000,"cache_read_input_tokens":1000000}`
	for model, want := range map[string]float64{
		"claude-fable-5-2":  8 + 40 + 0.20,
		"claude-mythos-5-2": 8 + 40 + 0.20,
		"claude-fable-5-1":  10 + 50 + 0.25,
		"claude-mythos-5-1": 10 + 50 + 0.25,
		"claude-fable-5":    10 + 50 + 1,
		"claude-mythos-5":   10 + 50 + 1,
		"claude-opus-5-6":   4 + 20 + 0.20,
		"claude-opus-5-5":   4 + 20 + 0.20,
		"claude-opus-4-5":   5 + 25 + 0.50,
		"claude-opus-4-1":   15 + 75 + 1.50,
		"claude-sonnet-5-6": 2 + 10 + 0.10,
		"claude-sonnet-5-5": 2 + 10 + 0.10,
		"claude-sonnet-5":   2 + 10 + 0.20,
	} {
		checkCost(t, model, transcriptCost(t, assistantLine("msg_1", model, usage)), want)
	}
}

// Haiku 5.5 charges more for a request whose whole prompt, cached tokens
// included, is over 100K tokens. Each request is priced on its own.
func TestCostHaikuLongPrompt(t *testing.T) {
	at := func(id string, cached int) string {
		return assistantLine(id, "claude-haiku-5-5",
			fmt.Sprintf(`{"cache_read_input_tokens":%d,"output_tokens":1000000}`, cached))
	}
	checkCost(t, "at the threshold", transcriptCost(t, at("msg_1", 100000)), 0.001+0.50)
	checkCost(t, "over it", transcriptCost(t, at("msg_1", 200000)), 0.01+2.50)
	checkCost(t, "one of each", transcriptCost(t, at("msg_1", 100000), at("msg_2", 200000)), 0.001+0.50+0.01+2.50)
}

// A 1-hour cache write costs 2x the input price, a 5-minute one 1.25x.
func TestCostOneHourCacheWrites(t *testing.T) {
	usage := `{"cache_creation_input_tokens":3000000,` +
		`"cache_creation":{"ephemeral_5m_input_tokens":1000000,"ephemeral_1h_input_tokens":2000000}}`

	got := transcriptCost(t, assistantLine("msg_1", "claude-sonnet-5-6", usage))

	checkCost(t, "1M 5-minute and 2M 1-hour", got, 2.50+2*4.00)
}
