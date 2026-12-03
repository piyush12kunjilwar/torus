package public

import (
	"errors"
	"net/url"
	"strconv"

	"github.com/HyperbolicLabs/torus/internal/store"
)

// Query parameters shared by /results and /v1/results:
//
//	sku    GPU SKU, exact
//	nodes  node count, exact
//	cpu    CPU name, exact
//	mem    minimum memory per node, GiB
//	sort   "newest" (default) or "busbw"
//	limit  at most publicListLimit (API only)
func parseFilter(q url.Values) (store.ListFilter, error) {
	f := store.ListFilter{SKU: q.Get("sku"), CPU: q.Get("cpu"), Limit: publicListLimit}
	var err error
	if f.Nodes, err = positive(q, "nodes"); err != nil {
		return f, err
	}
	gib, err := positive(q, "mem")
	if err != nil {
		return f, err
	}
	f.MinMemoryBytes = int64(gib) << 30
	if n, err := positive(q, "limit"); err != nil {
		return f, err
	} else if n > 0 {
		f.Limit = min(n, publicListLimit)
	}
	switch q.Get("sort") {
	case "", "newest":
	case "busbw":
		f.Sort = store.SortBusBW
	default:
		return f, errors.New(`sort must be "newest" or "busbw"`)
	}
	return f, nil
}

// positive parses an optional positive integer parameter; absent is 0.
func positive(q url.Values, name string) (int, error) {
	v := q.Get(name)
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 0, errors.New(name + " must be a positive integer")
	}
	return n, nil
}
