package store

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// openTestPostgres opens TORUS_TEST_DATABASE_URL in a fresh schema that is
// dropped when the test ends.
func openTestPostgres(t *testing.T) *Postgres {
	raw := os.Getenv("TORUS_TEST_DATABASE_URL")
	if raw == "" {
		t.Skip("TORUS_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	schema := fmt.Sprintf("torus_test_%d", time.Now().UnixNano())
	admin, err := pgx.Connect(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		admin.Close(context.Background())
	})
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	p, err := OpenPostgres(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	// Migrating again is a no-op.
	if err := Migrate(ctx, p.pool); err != nil {
		t.Fatal(err)
	}
	return p
}

func sub(id, digest, status string, at time.Time, peak float64) *NewSubmission {
	return &NewSubmission{
		Result: Result{
			Summary: Summary{
				ID: id, ReceivedAt: at, Status: status, SKU: "H200-SXM", GPUsPerNode: 8, Nodes: 1,
				HostDigest: "h_x", NCCLVersion: "2.32.3", Driver: "580", AllReducePeakBusBW: peak,
			},
			Payload: []byte(`{"apiVersion":"torus.hyperbolic.ai/v1alpha1","runs":[]}`),
		},
		PayloadDigest: digest,
		Private: Private{
			ManageTokenHash: "tok-" + id,
			CheckFailures:   []string{"f1"},
			PrivateDigests:  map[string]string{"h_x": "abcd"},
		},
	}
}

func TestPostgres(t *testing.T) {
	p := openTestPostgres(t)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)

	for _, s := range []*NewSubmission{
		sub("a", "d1", StatusListed, t0, 400),
		sub("b", "d2", StatusListed, t0.Add(time.Minute), 470),
		sub("q", "d3", StatusQuarantined, t0.Add(2*time.Minute), 900),
	} {
		if _, _, created, err := p.Create(ctx, s); err != nil || !created {
			t.Fatalf("create %s: created=%v err=%v", s.ID, created, err)
		}
	}
	// Same payload digest: existing id, token replaced.
	dup := sub("zzz", "d1", StatusListed, t0, 1)
	dup.Private.ManageTokenHash = "tok-new"
	id, status, created, err := p.Create(ctx, dup)
	if err != nil || created || id != "a" || status != StatusListed {
		t.Fatalf("dedupe: %s %s %v %v", id, status, created, err)
	}
	if err := p.DeleteByOwner(ctx, "a", "tok-a"); !errors.Is(err, ErrForbidden) {
		t.Errorf("old token: %v", err)
	}

	pg, err := p.List(ctx, ListFilter{Limit: 10})
	list := pg.Items
	if err != nil || len(list) != 2 || pg.Total != 2 || list[0].ID != "b" || list[1].ID != "a" {
		t.Fatalf("list: %+v %v", pg, err)
	}
	if pg, _ := p.List(ctx, ListFilter{Limit: 1}); len(pg.Items) != 1 || pg.Total != 2 {
		t.Errorf("limit keeps total: %+v", pg)
	}
	if pg, _ := p.List(ctx, ListFilter{Nodes: 2, Limit: 10}); pg.Total != 0 {
		t.Errorf("nodes filter: %+v", pg)
	}
	if pg, _ := p.List(ctx, ListFilter{MinMemoryBytes: 1, Limit: 10}); pg.Total != 0 {
		t.Errorf("memory filter must exclude hidden memory: %+v", pg)
	}
	if list[0].AllReducePeakBusBW != 470 || list[0].CPUModel != "" || list[0].FabricDigest != "" {
		t.Errorf("summary: %+v", list[0])
	}
	if l, _ := p.List(ctx, ListFilter{SKU: "B200-SXM", Limit: 10}); len(l.Items) != 0 {
		t.Errorf("sku filter: %+v", l)
	}
	skus, err := p.SKUs(ctx)
	if err != nil || len(skus) != 1 || skus[0] != (SKUCount{"H200-SXM", 2}) {
		t.Errorf("skus: %+v %v", skus, err)
	}
	le, total, err := p.Rank(ctx, "H200-SXM", 1, 470, "b")
	if err != nil || le != 1 || total != 1 {
		t.Errorf("rank: %d/%d %v", le, total, err)
	}

	r, err := p.Get(ctx, "q")
	if err != nil || r.Status != StatusQuarantined || string(r.Payload) == "" {
		t.Fatalf("get quarantined: %+v %v", r, err)
	}
	if _, err := p.Get(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing: %v", err)
	}

	// Admin reads include the private projection, never the token hash.
	ar, err := p.AdminGet(ctx, "a")
	if err != nil || ar.Private.ManageTokenHash != "" ||
		ar.Private.PrivateDigests["h_x"] != "abcd" || len(ar.Private.CheckFailures) != 1 || ar.PayloadDigest != "d1" {
		t.Fatalf("admin get: %+v %v", ar, err)
	}
	al, err := p.AdminList(ctx, StatusQuarantined, 10)
	if err != nil || len(al) != 1 || al[0].ID != "q" {
		t.Errorf("admin list: %+v %v", al, err)
	}

	if err := p.SetStatus(ctx, "b", StatusHidden, "alice", "spam"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Get(ctx, "b"); !errors.Is(err, ErrNotFound) {
		t.Errorf("hidden get: %v", err)
	}
	if err := p.SetStatus(ctx, "nope", StatusHidden, "alice", "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("status of missing: %v", err)
	}

	if err := p.DeleteByOwner(ctx, "a", "tok-new"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Get(ctx, "a"); !errors.Is(err, ErrGone) {
		t.Errorf("deleted get: %v", err)
	}
	if err := p.DeleteByOwner(ctx, "a", "tok-new"); !errors.Is(err, ErrGone) {
		t.Errorf("second delete: %v", err)
	}
	if err := p.AdminDelete(ctx, "q", "alice", "abuse"); err != nil {
		t.Fatal(err)
	}
	var privRows, actions int
	p.pool.QueryRow(ctx, `SELECT count(*) FROM submission_private`).Scan(&privRows)
	p.pool.QueryRow(ctx, `SELECT count(*) FROM admin_actions WHERE actor = 'alice'`).Scan(&actions)
	if privRows != 1 || actions != 2 {
		t.Errorf("private rows = %d (want 1), admin actions = %d (want 2)", privRows, actions)
	}
	if _, _, _, err := p.Create(ctx, sub("bad", "d9", "weird", t0, 0)); err == nil {
		t.Error("status CHECK constraint not enforced")
	}
}
