package harness

import "strings"

type tokenRates struct {
	prefix    string
	input     float64 // USD per 1M uncached input tokens
	cacheRead float64 // USD per 1M cached input tokens
	output    float64 // USD per 1M output/thinking tokens
}

// _rates lists standard PAYG USD-per-1M-token rates used when a harness CLI does not report cost_usd.
var _rates = []tokenRates{
	{"claude-opus-5-6", 4.0, 0.2, 20.0},
	{"claude-sonnet-5-6", 2.0, 0.1, 10.0},
	{"claude-opus-5-5", 4.0, 0.2, 20.0},
	{"claude-sonnet-5-5", 2.0, 0.1, 10.0},
	{"claude-haiku-5-5", 0.1, 0.01, 0.5},
	{"claude-opus", 4.0, 0.2, 20.0},
	{"opus", 4.0, 0.2, 20.0},
	{"claude-sonnet", 2.0, 0.1, 10.0},
	{"sonnet", 2.0, 0.1, 10.0},
	{"claude-haiku", 0.1, 0.01, 0.5},
	{"haiku", 0.1, 0.01, 0.5},
	{"gemini-4-carbon", 4.0, 0.2, 20.0},
	{"gemini-4-neon", 3.0, 0.15, 15.0},
	{"gemini-pro-orchestrator-neon", 3.0, 0.15, 15.0},
	{"gemini-pro-orchestrator", 4.0, 0.2, 20.0},
	{"gemini-helium", 1.5, 0.075, 7.5},
	{"gemini-4-hydrogen", 1.5, 0.075, 7.5},
}

var _defaultRates = tokenRates{input: 2.0, cacheRead: 0.1, output: 10.0}

// EstimateCost computes estimated USD cost from token counts and model name.
func EstimateCost(model string, uncachedInput, cacheRead, output int64) float64 {
	if uncachedInput <= 0 && cacheRead <= 0 && output <= 0 {
		return 0
	}
	m := strings.ToLower(strings.TrimSpace(model))
	r := _defaultRates
	for _, cand := range _rates {
		if strings.Contains(m, cand.prefix) {
			r = cand
			break
		}
	}
	return (float64(uncachedInput)*r.input +
		float64(cacheRead)*r.cacheRead +
		float64(output)*r.output) / 1e6
}
