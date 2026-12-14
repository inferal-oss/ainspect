package usage

import (
	"strings"

	"github.com/inferal-oss/ainspect/internal/harness"
)

// price is a model's list price in dollars per million tokens.
type price struct{ in, write, read, out float64 }

// prices maps a model-name fragment to its price, most specific first.
// Limits weigh usage roughly like price does: output costs more than
// input, cache reads far less, a large model more than a small one. Only
// the ratios matter; calibration against the limit sets the scale.
var prices = []struct {
	match string
	p     price
}{
	{"claude-3-opus", price{15, 18.75, 1.5, 75}},
	{"opus-4-0", price{15, 18.75, 1.5, 75}},
	{"opus-4-1", price{15, 18.75, 1.5, 75}},
	{"opus-4-2025", price{15, 18.75, 1.5, 75}},
	{"opus", price{5, 6.25, 0.5, 25}},
	{"sonnet", price{3, 3.75, 0.3, 15}},
	{"haiku", price{1, 1.25, 0.1, 5}},
	{"mini", price{0.25, 0.25, 0.025, 2}},
	{"gpt", price{1.25, 1.25, 0.125, 10}},
	{"codex", price{1.25, 1.25, 0.125, 10}},
}

var defaultPrice = price{3, 3.75, 0.3, 15}

func priceOf(model string) price {
	model = strings.ToLower(model)
	for _, p := range prices {
		if strings.Contains(model, p.match) {
			return p.p
		}
	}
	return defaultPrice
}

// Weight is what an event takes from a limit, in dollars at list price:
// the harness's own cost when it reports one.
func Weight(e harness.UsageEvent) float64 {
	if e.Cost > 0 {
		return e.Cost
	}
	p := priceOf(e.Model)
	return (float64(e.Input)*p.in + float64(e.CacheWrite)*p.write + float64(e.CacheRead)*p.read + float64(e.Output)*p.out) / 1e6
}
