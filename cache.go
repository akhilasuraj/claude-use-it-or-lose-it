package main

// The cache savings card answers "how well does prompt caching work, and what would these
// requests have cost without it?". Both answers come from the token tallies of cost.go.

// cacheStats is the prompt caching of some usage. It covers only models with a known price,
// so the hit rate and the dollar amounts describe the same tokens.
type cacheStats struct {
	Input, Read, Write int64   // prompt tokens: uncached, read from the cache, written to it
	Cost               float64 // API price as used, output included
	NoCache            float64 // API price had every prompt token been plain input
}

// cacheTally works out the caching of one model's usage. Without caching, tokens read from or
// written to the cache would have been sent as input; the output would have been the same.
func cacheTally(model string, long bool, t tokenTally) cacheStats {
	used, ok := priceTally(model, long, t)
	if !ok {
		return cacheStats{}
	}
	plain, _ := priceTally(model, long, tokenTally{Input: t.Input + t.CacheRead + t.CacheWrite, Output: t.Output})
	return cacheStats{Input: t.Input, Read: t.CacheRead, Write: t.CacheWrite, Cost: used.total(), NoCache: plain.total()}
}

func (c *cacheStats) add(o cacheStats) {
	c.Input += o.Input
	c.Read += o.Read
	c.Write += o.Write
	c.Cost += o.Cost
	c.NoCache += o.NoCache
}

// prompt is every token sent to the model, cached or not.
func (c cacheStats) prompt() int64 { return c.Input + c.Read + c.Write }

// hitRate is the share of prompt tokens read from the cache, 0 to 1.
func (c cacheStats) hitRate() float64 { return share(c.Read, c.prompt()) }

// saved is what caching saved. It is negative when cache writes, which cost more than plain
// input, were not read back often enough to pay off.
func (c cacheStats) saved() float64 { return c.NoCache - c.Cost }

func share(part, whole int64) float64 {
	if whole <= 0 {
		return 0
	}
	return float64(part) / float64(whole)
}
