package harness

import "strings"

type tokenRates struct {
	prefix    string
	input     float64 // USD per 1M uncached input tokens
	cacheRead float64 // USD per 1M cached input tokens
	output    float64 // USD per 1M output/thinking tokens
}

// _rates lists approximate USD-per-1M-token rates used when a harness CLI does not report cost_usd.
var _rates = []tokenRates{
	{"claude-opus", 15.0, 1.5, 75.0},
	{"opus", 15.0, 1.5, 75.0},
	{"claude-sonnet", 3.0, 0.3, 15.0},
	{"sonnet", 3.0, 0.3, 15.0},
	{"claude-haiku", 0.8, 0.08, 4.0},
	{"haiku", 0.8, 0.08, 4.0},
	{"gemini-4-neon", 2.5, 0.25, 15.0},
	{"gemini-pro", 2.5, 0.25, 15.0},
	{"gemini-4-carbon", 0.5, 0.05, 3.0},
	{"gemini-helium", 0.3, 0.03, 1.5},
	{"gemini-4-hydrogen", 0.15, 0.015, 0.6},
}

var _defaultRates = tokenRates{input: 1.25, cacheRead: 0.15, output: 5.0}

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
