package translate

import (
	"math"
	"strings"
)

// Price is USD per 1M tokens (Standard tier, short context).
type Price struct{ Input, CachedInput, Output float64 }

// PricesDate is when Prices was copied from https://developers.openai.com/api/docs/pricing.
const PricesDate = "2026-12-24"

// Prices of models that SubLETool is likely to use. A model missing here gets an
// estimate in tokens and time only.
var Prices = map[string]Price{
	"gpt-6.3-astra": {8, 0.40, 40},
	"gpt-6.2-astra": {8, 0.40, 40},
	"gpt-6.2-sol":   {2, 0.10, 10},
	"gpt-6-astra":   {10, 1.00, 50},
	"gpt-6.1-sol":   {2, 0.10, 10},
	"gpt-6.1-terra": {1, 0.05, 5},
	"gpt-6-luna":    {0.10, 0.01, 0.50},
	"gpt-6-sol":     {2, 0.20, 10},
	"gpt-5.6-sol":   {5, 0.50, 30},
	"gpt-5.6-terra": {2, 0.20, 12},
	"gpt-5.6-luna":  {0.20, 0.02, 1.20},
	"gpt-5.5":       {5, 0.50, 30},
	"gpt-5.5-pro":   {30, 0, 180},
	"gpt-5.4":       {2.50, 0.25, 15},
	"gpt-5.4-pro":   {30, 0, 180},
	"gpt-5.4-mini":  {0.75, 0.075, 4.50},
}

// Estimate is the expected cost of translating some text with the current settings.
type Estimate struct {
	Lines        int     `json:"lines"`
	Chars        int     `json:"chars"`
	InputTokens  int64   `json:"input_tokens"`
	OutputTokens int64   `json:"output_tokens"`
	CostUSD      float64 `json:"cost_usd"`
	Priced       bool    `json:"priced"` // false: model not in Prices, CostUSD is 0
	Seconds      float64 `json:"seconds"`
}

// Calibrated on gpt-6-luna, 200 lines of an English comedy show (31 chars/line):
// measured 8 047 input / 4 149 output tokens, 14.4 s, for the glossary pass + 3 batches.
const (
	enCharsPerToken      = 4.0   // source text in the request
	ruCharsPerToken      = 3.6   // translated text in the answer
	outPerSrcChar        = 0.9   // the translation is ~10% shorter than the source
	jsonTokensIn         = 6     // {"id":…,"text":…} wrapping per line, request
	jsonTokensOut        = 9     // same in the answer
	idTokensGlossary     = 3     // "123: " per line in the glossary request
	promptTokens         = 500   // translation rules + title
	glossaryPromptTokens = 350   // glossary instructions
	secPerOutToken       = 0.007 // generation speed of one request (~140 tok/s measured on gpt-6-luna)
	requestOverhead      = 1.5   // seconds per request before the first token
)

// glossaryOut is the expected size of the glossary answer (it is repeated in every batch prompt).
func glossaryOut(lines int) float64 { return math.Min(1500, math.Max(300, 250+2*float64(lines))) }

// EstimateText estimates one file of lines/chars to be translated with opts.
func EstimateText(lines, chars int, opts Options) Estimate {
	e := Estimate{Lines: lines, Chars: chars}
	if lines <= 0 {
		return e
	}
	batch := max(opts.BatchSize, 1)
	nBatches := (lines + batch - 1) / batch
	src := float64(chars) / enCharsPerToken
	gOut := glossaryOut(lines)

	glossaryIn := glossaryPromptTokens + src + idTokensGlossary*float64(lines)
	context := float64(nBatches*contextLines) * (src / float64(lines))
	batchesIn := float64(nBatches)*(promptTokens+gOut) + src + jsonTokensIn*float64(lines) + context
	text := float64(chars) * outPerSrcChar / ruCharsPerToken
	batchesOut := text + jsonTokensOut*float64(lines)

	e.InputTokens = int64(glossaryIn + batchesIn)
	e.OutputTokens = int64(gOut + batchesOut)
	if p, ok := Prices[strings.ToLower(opts.Model)]; ok {
		e.Priced = true
		e.CostUSD = (float64(e.InputTokens)*p.Input + float64(e.OutputTokens)*p.Output) / 1e6
	}

	// Time: the glossary first, then the batches in waves of `parallel`.
	perBatchOut := batchesOut / float64(nBatches)
	waves := math.Ceil(float64(nBatches) / float64(max(opts.Parallel, 1)))
	e.Seconds = (requestOverhead + gOut*secPerOutToken) + waves*(requestOverhead+perBatchOut*secPerOutToken)
	e.Seconds *= speedFactor(opts.Model)
	return e
}

// speedFactor: bigger tiers generate more slowly than Luna (rough).
func speedFactor(model string) float64 {
	m := strings.ToLower(model)
	switch {
	case strings.Contains(m, "luna"), strings.Contains(m, "mini"), strings.Contains(m, "nano"):
		return 1
	case strings.Contains(m, "terra"):
		return 1.5
	case strings.Contains(m, "astra"), strings.Contains(m, "pro"):
		return 3
	}
	return 2
}

// Sum adds up estimates (time: files run file_parallel at a time).
func Sum(files []Estimate, fileParallel int) Estimate {
	var t Estimate
	var secs []float64
	t.Priced = len(files) > 0
	for _, f := range files {
		t.Lines += f.Lines
		t.Chars += f.Chars
		t.InputTokens += f.InputTokens
		t.OutputTokens += f.OutputTokens
		t.CostUSD += f.CostUSD
		t.Priced = t.Priced && f.Priced
		secs = append(secs, f.Seconds)
	}
	// Files are processed fileParallel at a time; approximate by spreading total time over the slots,
	// but never less than the longest single file.
	total, longest := 0.0, 0.0
	for _, s := range secs {
		total += s
		longest = math.Max(longest, s)
	}
	t.Seconds = math.Max(longest, total/float64(max(fileParallel, 1)))
	return t
}
