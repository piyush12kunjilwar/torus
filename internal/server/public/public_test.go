package public

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/HyperbolicLabs/torus/internal/store"
)

const baseURL = "https://torus.example"

func golden(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("../../../testdata/payloads/h200-sxm-8gpu-dryrun.json")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// mutate decodes the golden payload, applies f and re-encodes it.
func mutate(t *testing.T, f func(doc map[string]any)) []byte {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(golden(t), &doc); err != nil {
		t.Fatal(err)
	}
	f(doc)
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type fixture struct {
	h   http.Handler
	mem *store.Memory
	now time.Time
}

func newFixture(t *testing.T) *fixture {
	f := &fixture{mem: store.NewMemory(), now: time.Date(2026, 12, 3, 6, 0, 0, 0, time.UTC)}
	f.h = New(f.mem, Config{
		BaseURL: baseURL,
		Pepper:  []byte("test-pepper"),
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:     func() time.Time { return f.now },
	})
	return f
}

func (f *fixture) do(method, path string, body []byte, hdr ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	return rec
}

func (f *fixture) submit(t *testing.T, body []byte, wantCode int) submitResponse {
	t.Helper()
	rec := f.do("POST", "/v1/submissions", body)
	if rec.Code != wantCode {
		t.Fatalf("POST /v1/submissions = %d, want %d: %s", rec.Code, wantCode, rec.Body)
	}
	var r submitResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestSubmitListAndRender(t *testing.T) {
	f := newFixture(t)
	r := f.submit(t, golden(t), http.StatusCreated)
	if r.Status != store.StatusListed {
		t.Fatalf("status = %q, want listed", r.Status)
	}
	if len(r.ID) != 26 || strings.ToLower(r.ID) != r.ID {
		t.Errorf("id %q: want 26 lowercase base32 chars", r.ID)
	}
	if r.URL != baseURL+"/r/"+r.ID {
		t.Errorf("url = %q", r.URL)
	}
	if !strings.HasPrefix(r.ManageToken, "tmt_") || len(r.ManageToken) != 4+43 {
		t.Errorf("manageToken = %q", r.ManageToken)
	}

	// List.
	rec := f.do("GET", "/v1/results", nil)
	var list struct{ Items []ResultCard }
	json.Unmarshal(rec.Body.Bytes(), &list)
	if len(list.Items) != 1 {
		t.Fatalf("list: %s", rec.Body)
	}
	it := list.Items[0]
	if it.SKU != "H200-SXM" || it.GPUsPerNode != 8 || it.Nodes != 1 || it.AllReducePeakBusBW != 479.62 || it.URL != r.URL {
		t.Errorf("item = %+v", it)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("CORS header = %q", got)
	}
	if !strings.Contains(rec.Header().Get("Cache-Control"), "stale-while-revalidate") {
		t.Errorf("Cache-Control = %q", rec.Header().Get("Cache-Control"))
	}
	if rec := f.do("GET", "/v1/results?sku=B200-SXM", nil); !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Errorf("sku filter: %s", rec.Body)
	}
	if rec := f.do("GET", "/v1/skus", nil); !strings.Contains(rec.Body.String(), `{"sku":"H200-SXM","count":1}`) {
		t.Errorf("skus: %s", rec.Body)
	}

	// Detail: re-keyed, redacted.
	rec = f.do("GET", "/v1/results/"+r.ID, nil)
	var detail ResultDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil || rec.Code != 200 {
		t.Fatalf("detail %d: %s", rec.Code, rec.Body)
	}
	h := detail.Submission.Hosts[0]
	if !strings.HasPrefix(h.Digest, "h_") || len(h.Digest) != 28 {
		t.Errorf("host digest = %q", h.Digest)
	}
	if !strings.HasPrefix(h.GPUs[0].Digest, "gpu_") || h.GPUs[0].Digest != h.Components[0].Digest {
		t.Errorf("gpu digest %q vs component %q", h.GPUs[0].Digest, h.Components[0].Digest)
	}
	stored := f.mem.Submissions()[0]
	if stored.HostDigest != h.Digest {
		t.Errorf("stored host digest %q != payload %q", stored.HostDigest, h.Digest)
	}
	if bytes.Contains(stored.Payload, []byte("sha256:")) {
		t.Error("stored payload contains a raw client digest")
	}
	if len(stored.Private.PrivateDigests) != 1+16 { // host + 8 GPUs + 8 NICs
		t.Errorf("private digests = %d", len(stored.Private.PrivateDigests))
	}
	vars := detail.Submission.Env.NCCLVariables
	if vars["NCCL_IB_HCA"] == redacted || vars["NCCL_SOCKET_IFNAME"] != redacted {
		t.Errorf("ncclVariables = %v", vars)
	}
	if rec := f.do("GET", "/v1/results/"+r.ID+"/raw", nil); rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), stored.Payload) {
		t.Errorf("raw: %d", rec.Code)
	}

	// Pages.
	rec = f.do("GET", "/r/"+r.ID, nil)
	body := rec.Body.String()
	for _, want := range []string{"H200-SXM", "479.6", "all_gather", "No other public H200-SXM results on 1 node yet", "580.178.04"} {
		if !strings.Contains(body, want) {
			t.Errorf("result page missing %q", want)
		}
	}
	rec = f.do("GET", "/", nil)
	body = rec.Body.String()
	for _, want := range []string{"/r/" + r.ID, "H200-SXM", "<math", "install.sh | sh -s -- bench"} {
		if !strings.Contains(body, want) {
			t.Errorf("index missing %q", want)
		}
	}
	if rec := f.do("GET", "/?sku=B300-SXM", nil); strings.Contains(rec.Body.String(), "/r/"+r.ID) {
		t.Error("index sku filter did not filter")
	}
}

func TestPercentile(t *testing.T) {
	f := newFixture(t)
	first := f.submit(t, golden(t), http.StatusCreated)
	f.now = f.now.Add(time.Minute)
	// A slower second result on the same SKU.
	second := f.submit(t, scaleBusBW(t, "all_reduce", 0.5), http.StatusCreated)
	if body := f.do("GET", "/r/"+first.ID, nil).Body.String(); !strings.Contains(body, "at or above 100% of 1 other public H200-SXM result on 1 node") {
		t.Errorf("first: compare line missing:\n%s", body)
	}
	if body := f.do("GET", "/r/"+second.ID, nil).Body.String(); !strings.Contains(body, "at or above 0% of 1") {
		t.Error("second: compare line missing")
	}
}

func scaleBusBW(t *testing.T, op string, factor float64) []byte {
	return mutate(t, func(doc map[string]any) {
		for _, run := range doc["runs"].([]any) {
			run := run.(map[string]any)
			if run["op"] != op {
				continue
			}
			for _, row := range run["rows"].([]any) {
				for _, k := range []string{"outOfPlace", "inPlace"} {
					st := row.(map[string]any)[k].(map[string]any)
					st["busBwGBps"] = st["busBwGBps"].(float64) * factor
				}
			}
		}
	})
}

func TestQuarantineInflatedBusBW(t *testing.T) {
	f := newFixture(t)
	r := f.submit(t, scaleBusBW(t, "all_reduce", 2), http.StatusCreated)
	if r.Status != store.StatusQuarantined {
		t.Fatalf("status = %q, want quarantined", r.Status)
	}
	if rec := f.do("GET", "/v1/results", nil); !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Errorf("quarantined result listed: %s", rec.Body)
	}
	rec := f.do("GET", "/r/"+r.ID, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Unlisted") {
		t.Fatalf("result page %d", rec.Code)
	}
	for k, want := range map[string]string{"Cache-Control": "no-store", "X-Robots-Tag": "noindex", "Referrer-Policy": "no-referrer"} {
		if got := rec.Header().Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	fails := f.mem.Submissions()[0].Private.CheckFailures
	if len(fails) != 1 || !strings.Contains(fails[0], "exceeds 480 GB/s bound") {
		t.Errorf("check failures = %q", fails)
	}
}

func TestRejects(t *testing.T) {
	f := newFixture(t)
	for name, tc := range map[string]struct {
		body []byte
		code int
	}{
		"bad apiVersion": {mutate(t, func(d map[string]any) { d["apiVersion"] = "torus.hyperbolic.ai/v0" }), 400},
		"bad kind":       {mutate(t, func(d map[string]any) { d["kind"] = "Other" }), 400},
		"no hosts":       {mutate(t, func(d map[string]any) { d["hosts"] = []any{} }), 400},
		"no runs":        {mutate(t, func(d map[string]any) { d["runs"] = []any{} }), 400},
		"not json":       {[]byte("{"), 400},
		"bad label": {mutate(t, func(d map[string]any) {
			d["metadata"].(map[string]any)["labels"] = map[string]any{"provider": "a b"}
		}), 422},
		"too big": {bytes.Repeat([]byte(" "), maxSubmissionBytes+1), 413},
	} {
		rec := f.do("POST", "/v1/submissions", tc.body)
		if rec.Code != tc.code {
			t.Errorf("%s: code = %d, want %d: %s", name, rec.Code, tc.code, rec.Body)
		}
		if !strings.Contains(rec.Body.String(), `"error"`) {
			t.Errorf("%s: body %s", name, rec.Body)
		}
	}
}

func TestDedupeAndDelete(t *testing.T) {
	f := newFixture(t)
	first := f.submit(t, golden(t), http.StatusCreated)
	again := f.submit(t, golden(t), http.StatusOK)
	if again.ID != first.ID || again.ManageToken == first.ManageToken {
		t.Fatalf("dedupe: %+v vs %+v", again, first)
	}
	path := "/v1/submissions/" + first.ID
	if rec := f.do("DELETE", path, nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("no token = %d", rec.Code)
	}
	if rec := f.do("DELETE", path, nil, "Authorization", "Bearer "+first.ManageToken); rec.Code != http.StatusForbidden {
		t.Errorf("superseded token = %d, want 403", rec.Code)
	}
	if rec := f.do("DELETE", path, nil, "Authorization", "Bearer "+again.ManageToken); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d: %s", rec.Code, rec.Body)
	}
	for _, p := range []string{"/v1/results/" + first.ID, "/v1/results/" + first.ID + "/raw", "/r/" + first.ID} {
		if rec := f.do("GET", p, nil); rec.Code != http.StatusGone {
			t.Errorf("GET %s = %d, want 410", p, rec.Code)
		}
	}
	if rec := f.do("DELETE", path, nil, "Authorization", "Bearer "+again.ManageToken); rec.Code != http.StatusGone {
		t.Errorf("second delete = %d, want 410", rec.Code)
	}
	if rec := f.do("GET", "/v1/results/nope", nil); rec.Code != http.StatusNotFound {
		t.Errorf("unknown id = %d", rec.Code)
	}
}

func TestMiscRoutes(t *testing.T) {
	f := newFixture(t)
	rec := f.do("GET", "/install.sh", nil)
	if rec.Code != 200 || !strings.HasPrefix(rec.Body.String(), "#!/bin/sh") || rec.Header().Get("Content-Type") != "text/x-shellscript; charset=utf-8" {
		t.Errorf("install.sh: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	for _, p := range []string{"/healthz", "/readyz", "/static/style.css", "/static/copy.js"} {
		if rec := f.do("GET", p, nil); rec.Code != 200 {
			t.Errorf("GET %s = %d", p, rec.Code)
		}
	}
	if rec := f.do("POST", "/v1/results", nil); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /v1/results = %d", rec.Code)
	}
	if rec := f.do("GET", "/nope", nil); rec.Code != http.StatusNotFound {
		t.Errorf("GET /nope = %d", rec.Code)
	}
}

// The public listener must not serve admin routes or depend on the admin
// package.
func TestNoAdminSurface(t *testing.T) {
	f := newFixture(t)
	for _, m := range []string{"GET", "POST", "DELETE"} {
		for _, p := range []string{"/admin", "/admin/v1/submissions", "/admin/v1/submissions/x", "/admin/v1/submissions/x/status"} {
			if rec := f.do(m, p, nil); rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
				t.Errorf("%s %s = %d", m, p, rec.Code)
			}
		}
	}
	out, err := exec.Command("go", "list", "-deps", ".").Output()
	if err != nil {
		t.Skipf("go list: %v", err)
	}
	if strings.Contains(string(out), "internal/server/admin") {
		t.Error("internal/server/public depends on internal/server/admin")
	}
}

func TestNCCLVariableAllowed(t *testing.T) {
	for name, want := range map[string]bool{
		"NCCL_ALGO":            true,
		"NCCL_IB_HCA":          true,
		"NCCL_IB_GID_INDEX":    true,
		"NCCL_NET_GDR_LEVEL":   true,
		"NCCL_P2P_LEVEL":       true,
		"NCCL_SOCKET_IFNAME":   false,
		"NCCL_IB_ADDR_FAMILY":  false,
		"NCCL_COMM_ID":         false,
		"NCCL_HOSTID":          false,
		"NCCL_IB_HOST_ADDRESS": false,
		"FOO":                  false,
	} {
		if got := ncclVariableAllowed(name); got != want {
			t.Errorf("%s: got %v, want %v", name, got, want)
		}
	}
}

func TestPublicListCap(t *testing.T) {
	f := newFixture(t)
	const n = publicListLimit + 3
	for i := range n {
		f.submit(t, mutate(t, func(doc map[string]any) {
			doc["metadata"].(map[string]any)["labels"] = map[string]any{"run": fmt.Sprint(i)}
		}), http.StatusCreated)
	}

	rec := f.do("GET", "/v1/results?limit=200", nil)
	var list struct {
		Items []json.RawMessage `json:"items"`
		Total int               `json:"total"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != publicListLimit || list.Total != n {
		t.Errorf("items=%d total=%d, want %d of %d", len(list.Items), list.Total, publicListLimit, n)
	}

	page := f.do("GET", "/", nil).Body.String()
	if !strings.Contains(page, fmt.Sprintf("Showing %d of %d", publicListLimit, n)) || !strings.Contains(page, "Accounts coming soon") {
		t.Error("landing page should show the cap and the account call to action")
	}
}

func TestListFilters(t *testing.T) {
	f := newFixture(t)
	f.submit(t, golden(t), http.StatusCreated)
	for path, want := range map[string]int{
		"/v1/results?nodes=1":                      http.StatusOK,
		"/v1/results?sort=busbw&mem=256&cpu=x":     http.StatusOK,
		"/v1/results?sort=fastest":                 http.StatusBadRequest,
		"/v1/results?mem=-1":                       http.StatusBadRequest,
		"/results?sku=H200-SXM&nodes=1&sort=busbw": http.StatusOK,
		"/results?nodes=two":                       http.StatusBadRequest,
	} {
		if rec := f.do("GET", path, nil); rec.Code != want {
			t.Errorf("GET %s = %d, want %d", path, rec.Code, want)
		}
	}
	var list struct{ Total int }
	json.Unmarshal(f.do("GET", "/v1/results?nodes=2", nil).Body.Bytes(), &list)
	if list.Total != 0 {
		t.Errorf("nodes=2 matched %d single-node results", list.Total)
	}
}

func TestViewPage(t *testing.T) {
	f := newFixture(t)
	rec := f.do("GET", "/view", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /view = %d", rec.Code)
	}
	for k, want := range map[string]string{"X-Robots-Tag": "noindex", "Referrer-Policy": "no-referrer"} {
		if got := rec.Header().Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	if b := rec.Body.String(); !strings.Contains(b, "Not published or verified") || !strings.Contains(b, "/static/view.js") {
		t.Error("view page must carry the unverified banner and its script")
	}
}

func TestInstallPointsAtThisSite(t *testing.T) {
	for base, want := range map[string]string{
		"https://torus.staging.example":  "https://torus.staging.example",
		"":                               defaultSite,
		"https://evil.example/$(reboot)": defaultSite,
	} {
		script := string(installFor(siteURL(base)))
		if !strings.Contains(script, `site="${TORUS_SITE:-`+want+`}"`) {
			t.Errorf("base %q: install.sh does not default to %s", base, want)
		}
	}
	f := newFixture(t)
	if b := f.do("GET", "/install.sh", nil, "Host", "evil.example").Body.String(); strings.Contains(b, "evil.example") {
		t.Error("install.sh must not take its site from the Host header")
	}
}
