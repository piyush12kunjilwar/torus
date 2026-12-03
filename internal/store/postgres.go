package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Postgres is a Store backed by PostgreSQL.
type Postgres struct {
	pool *pgxpool.Pool
}

// OpenPostgres connects to url and applies pending migrations.
func OpenPostgres(ctx context.Context, url string) (*Postgres, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	if err := Migrate(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	return &Postgres{pool: pool}, nil
}

// Close releases the connection pool.
func (p *Postgres) Close() { p.pool.Close() }

func (p *Postgres) Ping(ctx context.Context) error { return p.pool.Ping(ctx) }

func (p *Postgres) Create(ctx context.Context, s *NewSubmission) (id, status string, created bool, err error) {
	failures, err := json.Marshal(nonNil(s.Private.CheckFailures))
	if err != nil {
		return "", "", false, err
	}
	digests, err := json.Marshal(s.Private.PrivateDigests)
	if err != nil {
		return "", "", false, err
	}
	err = pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			INSERT INTO submissions (id, payload_digest, received_at, status, sku, gpus_per_node,
				nodes, host_digest, fabric_digest, nccl_version, driver, cpu_model, memory_bytes,
				all_reduce_peak_busbw, payload, cpu_sockets, cpu_cores)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)
			ON CONFLICT (payload_digest) DO NOTHING`,
			s.ID, s.PayloadDigest, s.ReceivedAt, s.Status, s.SKU, s.GPUsPerNode,
			s.Nodes, s.HostDigest, nullString(s.FabricDigest), s.NCCLVersion, s.Driver,
			nullString(s.CPUModel), nullInt(s.MemoryBytes), nullFloat(s.AllReducePeakBusBW),
			string(s.Payload), nullInt(int64(s.CPUSockets)), nullInt(int64(s.CPUCores)))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 { // identical document already stored
			if err := tx.QueryRow(ctx, `SELECT id, status FROM submissions WHERE payload_digest = $1`,
				s.PayloadDigest).Scan(&id, &status); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `UPDATE submission_private SET manage_token_hash = $2 WHERE id = $1`,
				id, s.Private.ManageTokenHash)
			return err
		}
		id, status, created = s.ID, s.Status, true
		_, err = tx.Exec(ctx, `
			INSERT INTO submission_private (id, manage_token_hash, check_failures, private_digests)
			VALUES ($1, $2, $3, $4)`,
			s.ID, s.Private.ManageTokenHash, string(failures), string(digests))
		return err
	})
	return id, status, created, err
}

// summaryCols must match scanSummary.
const summaryCols = `s.id, s.received_at, s.status, s.sku, s.gpus_per_node, s.nodes, s.host_digest,
	coalesce(s.fabric_digest, ''), s.nccl_version, s.driver, coalesce(s.cpu_model, ''),
	coalesce(s.memory_bytes, 0), coalesce(s.all_reduce_peak_busbw, 0),
	coalesce(s.cpu_sockets, 0), coalesce(s.cpu_cores, 0)`

func summaryDest(s *Summary) []any {
	return []any{&s.ID, &s.ReceivedAt, &s.Status, &s.SKU, &s.GPUsPerNode, &s.Nodes,
		&s.HostDigest, &s.FabricDigest, &s.NCCLVersion, &s.Driver, &s.CPUModel,
		&s.MemoryBytes, &s.AllReducePeakBusBW, &s.CPUSockets, &s.CPUCores}
}

func (p *Postgres) Get(ctx context.Context, id string) (*Result, error) {
	var r Result
	var payload []byte
	err := p.pool.QueryRow(ctx, `SELECT `+summaryCols+`, s.payload FROM submissions s
		WHERE s.id = $1 AND s.status <> 'hidden'`, id).Scan(append(summaryDest(&r.Summary), &payload)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, p.notFoundOrGone(ctx, id)
	}
	if err != nil {
		return nil, err
	}
	r.Payload = payload
	return &r, nil
}

func (p *Postgres) notFoundOrGone(ctx context.Context, id string) error {
	var gone bool
	if err := p.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tombstones WHERE id = $1)`, id).Scan(&gone); err != nil {
		return err
	}
	if gone {
		return ErrGone
	}
	return ErrNotFound
}

func (p *Postgres) List(ctx context.Context, f ListFilter) (Page, error) {
	order := `s.received_at DESC, s.id`
	if f.Sort == SortBusBW {
		order = `s.all_reduce_peak_busbw DESC NULLS LAST, ` + order
	}
	rows, err := p.pool.Query(ctx, `SELECT `+summaryCols+`, count(*) OVER () FROM submissions s
		WHERE s.status = 'listed'
			AND ($1 = '' OR s.sku = $1)
			AND ($2 = 0 OR s.nodes = $2)
			AND ($3 = '' OR s.cpu_model = $3)
			AND ($4 = 0 OR s.memory_bytes >= $4)
		ORDER BY `+order+` LIMIT $5`, f.SKU, f.Nodes, f.CPU, f.MinMemoryBytes, f.Limit)
	if err != nil {
		return Page{}, err
	}
	var pg Page
	pg.Items, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Summary, error) {
		var s Summary
		return s, row.Scan(append(summaryDest(&s), &pg.Total)...)
	})
	return pg, err
}

func (p *Postgres) CPUs(ctx context.Context) ([]string, error) {
	rows, err := p.pool.Query(ctx, `SELECT cpu_model FROM submissions
		WHERE status = 'listed' AND cpu_model <> ''
		GROUP BY cpu_model ORDER BY count(*) DESC, cpu_model`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (p *Postgres) SKUs(ctx context.Context) ([]SKUCount, error) {
	rows, err := p.pool.Query(ctx, `SELECT sku, count(*) FROM submissions
		WHERE status = 'listed' GROUP BY sku ORDER BY count(*) DESC, sku`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (SKUCount, error) {
		var c SKUCount
		return c, row.Scan(&c.SKU, &c.Count)
	})
}

func (p *Postgres) Rank(ctx context.Context, sku string, nodes int, busbw float64, excludeID string) (int, int, error) {
	var le, total int
	err := p.pool.QueryRow(ctx, `SELECT
			count(*) FILTER (WHERE all_reduce_peak_busbw <= $3),
			count(*)
		FROM submissions
		WHERE status = 'listed' AND sku = $1 AND nodes = $2 AND id <> $4
			AND all_reduce_peak_busbw IS NOT NULL`,
		sku, nodes, busbw, excludeID).Scan(&le, &total)
	if err != nil {
		return 0, 0, fmt.Errorf("rank: %w", err)
	}
	return le, total, nil
}

func (p *Postgres) DeleteByOwner(ctx context.Context, id, tokenHash string) error {
	return pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		var stored string
		err := tx.QueryRow(ctx, `SELECT manage_token_hash FROM submission_private WHERE id = $1 FOR UPDATE`,
			id).Scan(&stored)
		if errors.Is(err, pgx.ErrNoRows) {
			return p.notFoundOrGone(ctx, id)
		}
		if err != nil {
			return err
		}
		if stored != tokenHash {
			return ErrForbidden
		}
		return deleteTx(ctx, tx, id, ActorOwner, "deleted by submitter")
	})
}

// deleteTx removes a submission (private row cascades) and leaves a
// tombstone.
func deleteTx(ctx context.Context, tx pgx.Tx, id, actor, reason string) error {
	tag, err := tx.Exec(ctx, `DELETE FROM submissions WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	_, err = tx.Exec(ctx, `INSERT INTO tombstones (id, actor, reason) VALUES ($1, $2, $3)`, id, actor, reason)
	return err
}

// adminCols must match adminDest.
const adminCols = summaryCols + `, s.payload_digest,
	coalesce(p.check_failures, '[]'), coalesce(p.private_digests, '{}')`

type adminScan struct {
	rec               AdminRecord
	failures, digests []byte
}

func (a *adminScan) dest() []any {
	return append(summaryDest(&a.rec.Summary), &a.rec.PayloadDigest, &a.failures, &a.digests)
}

func (a *adminScan) finish() (AdminRecord, error) {
	if err := json.Unmarshal(a.failures, &a.rec.Private.CheckFailures); err != nil {
		return a.rec, err
	}
	if err := json.Unmarshal(a.digests, &a.rec.Private.PrivateDigests); err != nil {
		return a.rec, err
	}
	return a.rec, nil
}

func (p *Postgres) AdminList(ctx context.Context, status string, limit int) ([]AdminRecord, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+adminCols+` FROM submissions s
		LEFT JOIN submission_private p ON p.id = s.id
		WHERE ($1 = '' OR s.status = $1)
		ORDER BY s.received_at DESC, s.id LIMIT $2`, status, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (AdminRecord, error) {
		var a adminScan
		if err := row.Scan(a.dest()...); err != nil {
			return a.rec, err
		}
		return a.finish()
	})
}

func (p *Postgres) AdminGet(ctx context.Context, id string) (*AdminRecord, error) {
	var a adminScan
	var payload []byte
	err := p.pool.QueryRow(ctx, `SELECT `+adminCols+`, s.payload FROM submissions s
		LEFT JOIN submission_private p ON p.id = s.id WHERE s.id = $1`, id).Scan(append(a.dest(), &payload)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rec, err := a.finish()
	rec.Payload = payload
	return &rec, err
}

func (p *Postgres) SetStatus(ctx context.Context, id, status, actor, reason string) error {
	return pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE submissions SET status = $2 WHERE id = $1`, id, status)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return logAction(ctx, tx, actor, "status:"+status, id, reason)
	})
}

func (p *Postgres) AdminDelete(ctx context.Context, id, actor, reason string) error {
	return pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		if err := deleteTx(ctx, tx, id, actor, reason); err != nil {
			return err
		}
		return logAction(ctx, tx, actor, "delete", id, reason)
	})
}

func logAction(ctx context.Context, tx pgx.Tx, actor, action, id, reason string) error {
	_, err := tx.Exec(ctx, `INSERT INTO admin_actions (actor, action, submission_id, reason)
		VALUES ($1, $2, $3, $4)`, actor, action, id, reason)
	return err
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullInt(n int64) any {
	if n == 0 {
		return nil
	}
	return n
}

func nullFloat(f float64) any {
	if f == 0 {
		return nil
	}
	return f
}
