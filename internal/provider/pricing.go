package provider

// Price table — ESTIMATES ONLY.
//
// These per-model prices (USD per 1M tokens) exist so the ledger can
// show roughly what traffic costs. They are NOT billing data and the
// admin UI labels them as estimates wherever they appear.
//
// TODO(deploy): verify against current Google pricing before the
// stage-3 deployment; list prices drift.
//
// Sources at time of writing (Dec 2025, from memory of the published
// Gemini API price list — treat as unverified):
//   - gemini-2.5-flash-lite: $0.10 input / $0.40 output per 1M tokens
//   - gemini-2.5-flash:      $0.30 input / $2.50 output per 1M tokens
//
// The seeded routes currently point at the gemini-3.5-* models (the
// dev account cannot call the 2.5 generation). Those models have NO
// entries here on purpose: their prices are unverified, and an
// invented price is worse than the ledger's honest 0 ("unknown").
// Add them when the deploy-time price check happens.
type Price struct {
	InputPer1M  float64
	OutputPer1M float64
}

var Prices = map[string]Price{
	"gemini-2.5-flash-lite": {InputPer1M: 0.10, OutputPer1M: 0.40},
	"gemini-2.5-flash":      {InputPer1M: 0.30, OutputPer1M: 2.50},
}

// EstimateCostUSD returns the estimated cost of one request, or 0 for
// models with no price-table entry (cost unknown, shown as 0 in the
// ledger rather than invented).
func EstimateCostUSD(model string, promptTokens, completionTokens int) float64 {
	p, ok := Prices[model]
	if !ok {
		return 0
	}
	return float64(promptTokens)/1e6*p.InputPer1M +
		float64(completionTokens)/1e6*p.OutputPer1M
}
