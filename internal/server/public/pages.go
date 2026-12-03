package public

import (
	"bytes"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"math"
	"net/http"
	"time"

	"github.com/HyperbolicLabs/torus/internal/share"
	"github.com/HyperbolicLabs/torus/internal/store"
	"github.com/HyperbolicLabs/torus/pkg/schema/v1alpha1"
	"github.com/HyperbolicLabs/torus/web"
)

const ()

var funcs = template.FuncMap{
	"gbps": func(v float64) string {
		if v <= 0 {
			return "–"
		}
		return fmt.Sprintf("%.1f", v)
	},
	"bytes": humanBytes,
	"mem":   memSize,
	"date":  func(t time.Time) string { return t.UTC().Format("2006-01-02") },
	"time":  func(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") },
}

var (
	indexTmpl   = parsePage("index.html")
	resultTmpl  = parsePage("result.html")
	resultsTmpl = parsePage("results.html")
	viewTmpl    = parsePage("view.html")
	errorTmpl   = parsePage("error.html")
)

func parsePage(name string) *template.Template {
	return template.Must(template.New(name).Funcs(funcs).ParseFS(web.Templates, "layout.html", "torus.html", name))
}

type indexView struct {
	Command   string
	SKUs      []store.SKUCount
	Selected  string
	Results   []store.Summary
	Total     int    // listed results matching the filter
	SignupURL string // empty: accounts are not available yet
}

// Hidden is how many listed results the anonymous page leaves out.
func (v indexView) Hidden() int { return v.Total - len(v.Results) }

func (h *handler) indexPage(w http.ResponseWriter, r *http.Request) {
	sku := r.URL.Query().Get("sku")
	skus, err := h.st.SKUs(r.Context())
	if err != nil {
		h.pageError(w, r, err)
		return
	}
	pg, err := h.st.List(r.Context(), store.ListFilter{SKU: sku, Limit: publicListLimit})
	if err != nil {
		h.pageError(w, r, err)
		return
	}
	setPublicCaching(w)
	h.render(w, r, indexTmpl, http.StatusOK, indexView{
		Command: "curl -fsSL " + h.site + "/install.sh | sh -s -- bench", SKUs: skus, Selected: sku, Results: pg.Items,
		Total: pg.Total, SignupURL: h.cfg.SignupURL,
	})
}

// Choices offered by the /results filters. Any other value still works in
// the query string.
var (
	nodeChoices = []int{1, 2, 4, 8, 16, 32}
	memChoices  = []struct {
		GiB   int
		Label string
	}{{256, "256 GiB"}, {512, "512 GiB"}, {1024, "1 TiB"}, {1536, "1.5 TiB"}, {2048, "2 TiB"}}
)

type resultsView struct {
	Filter store.ListFilter
	MemGiB int
	SKUs   []store.SKUCount
	CPUs   []string
	Nodes  []int
	Mem    []struct {
		GiB   int
		Label string
	}
	Results   []store.Summary
	Total     int
	SignupURL string
	JSONPath  string
}

// Hidden is how many matching results the anonymous page leaves out.
func (v resultsView) Hidden() int { return v.Total - len(v.Results) }

// resultsPage is the full results table with filters.
func (h *handler) resultsPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	q.Del("limit")
	f, err := parseFilter(q)
	if err != nil {
		h.render(w, r, errorTmpl, http.StatusBadRequest, err.Error())
		return
	}
	skus, err := h.st.SKUs(r.Context())
	if err != nil {
		h.pageError(w, r, err)
		return
	}
	cpus, err := h.st.CPUs(r.Context())
	if err != nil {
		h.pageError(w, r, err)
		return
	}
	pg, err := h.st.List(r.Context(), f)
	if err != nil {
		h.pageError(w, r, err)
		return
	}
	json := "/v1/results"
	if enc := q.Encode(); enc != "" {
		json += "?" + enc
	}
	setPublicCaching(w)
	h.render(w, r, resultsTmpl, http.StatusOK, resultsView{
		Filter: f, MemGiB: int(f.MinMemoryBytes >> 30), SKUs: skus, CPUs: cpus,
		Nodes: nodeChoices, Mem: memChoices, Results: pg.Items, Total: pg.Total,
		SignupURL: h.cfg.SignupURL, JSONPath: json,
	})
}

type runView struct {
	Op, Scope        string
	Ranks, Nodes     int
	PeakBusBW, AlgBW float64
	SizeBytes        int64
	OverBound        bool
}

type resultView struct {
	store.Summary
	Listed   bool
	Product  string
	Runs     []runView
	Env      v1alpha1.Env
	Compare  string
	Bound    float64
	Labels   map[string]string
	JSONPath string
	CPU      *v1alpha1.CPU // nil when the submitter hid it
	Charts   []chart
	Tables   []sizeTable
}

func (h *handler) resultPage(w http.ResponseWriter, r *http.Request) {
	res, sub, err := h.fetchResult(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		h.render(w, r, errorTmpl, http.StatusNotFound, "No result with that ID.")
		return
	}
	if errors.Is(err, store.ErrGone) {
		h.render(w, r, errorTmpl, http.StatusGone, "This result was deleted.")
		return
	}
	if err != nil {
		h.pageError(w, r, err)
		return
	}
	v := resultView{
		Summary:  res.Summary,
		Listed:   res.Status == store.StatusListed,
		Env:      sub.Env,
		Labels:   sub.Metadata.Labels,
		Bound:    intraNodeBusBW[res.SKU],
		JSONPath: "/v1/results/" + res.ID,
	}
	if len(sub.Hosts) > 0 {
		if len(sub.Hosts[0].GPUs) > 0 {
			v.Product = sub.Hosts[0].GPUs[0].Product
		}
		v.CPU = sub.Hosts[0].CPU
	}
	v.Charts = sizeCharts(sub.Runs, res.Nodes)
	v.Tables = sizeTables(sub.Runs, res.Nodes)
	for _, run := range sub.Runs {
		pk := peakOf(run)
		v.Runs = append(v.Runs, runView{
			Op: run.Op, Scope: runScope(run), Ranks: run.Ranks, Nodes: run.Nodes,
			PeakBusBW: pk.BusBW, AlgBW: pk.AlgBW, SizeBytes: pk.SizeBytes,
			OverBound: v.Bound > 0 && pk.BusBW > v.Bound*busBWTolerance,
		})
	}
	if res.AllReducePeakBusBW > 0 {
		le, total, err := h.st.Rank(r.Context(), res.SKU, res.Nodes, res.AllReducePeakBusBW, res.ID)
		if err != nil {
			h.pageError(w, r, err)
			return
		}
		v.Compare = compareLine(res.SKU, res.Nodes, le, total)
	}
	setResultCaching(w, res.Status)
	h.render(w, r, resultTmpl, http.StatusOK, v)
}

func compareLine(sku string, nodes, atOrBelow, total int) string {
	where := fmt.Sprintf("on %d node", nodes)
	if nodes != 1 {
		where += "s"
	}
	if total == 0 {
		return fmt.Sprintf("No other public %s results %s yet. This one sets the baseline.", sku, where)
	}
	pct := int(math.Round(100 * float64(atOrBelow) / float64(total)))
	noun := "result"
	if total != 1 {
		noun = "results"
	}
	return fmt.Sprintf("all_reduce peak busbw is at or above %d%% of %d other public %s %s %s.", pct, total, sku, noun, where)
}

func (h *handler) render(w http.ResponseWriter, r *http.Request, t *template.Template, code int, data any) {
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, "layout", data); err != nil {
		h.pageError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	w.Write(buf.Bytes())
}

func (h *handler) pageError(w http.ResponseWriter, r *http.Request, err error) {
	h.log.Error("page failed", "path", r.URL.Path, "err", err)
	w.Header().Set("Cache-Control", "no-store")
	var buf bytes.Buffer
	if errorTmpl.ExecuteTemplate(&buf, "layout", "Something went wrong. Try again shortly.") != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusInternalServerError)
	w.Write(buf.Bytes())
}

func staticHandler(fsys fs.FS) http.Handler {
	files := http.StripPrefix("/static/", http.FileServerFS(fsys))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=3600")
		files.ServeHTTP(w, r)
	})
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	v := float64(n) / float64(div)
	if v == math.Trunc(v) {
		return fmt.Sprintf("%.0f %ciB", v, "KMGTPE"[exp])
	}
	return fmt.Sprintf("%.1f %ciB", v, "KMGTPE"[exp])
}

// memSize shows installed memory as people quote it. The kernel reports a
// little less than what is installed, so round to two significant figures.
func memSize(n int64) string {
	if n <= 0 {
		return ""
	}
	gib := float64(n) / (1 << 30)
	if gib >= 1000 {
		return fmt.Sprintf("%.1f TiB", gib/1024)
	}
	return fmt.Sprintf("%.0f GiB", gib)
}

// viewPage serves the shell that draws a shared result from the URL
// fragment in the browser. The fragment never reaches the server, so the
// response is the same for every link and can be cached.
func (h *handler) viewPage(w http.ResponseWriter, r *http.Request) {
	setPublicCaching(w)
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Robots-Tag", "noindex")
	h.render(w, r, viewTmpl, http.StatusOK, struct{ MaxEncoded int }{share.MaxEncoded})
}
