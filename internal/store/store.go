// Package store persists submissions.
//
// Data is split in two: public columns (table submissions) and operator-only
// columns (table submission_private). The Public interface never returns
// private columns; only the Admin interface does. The public listener is
// handed a Public, so it can't read private data even by mistake.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// Submission statuses.
const (
	StatusListed      = "listed"      // on the public list
	StatusQuarantined = "quarantined" // failed an auto-check; reachable by link only
	StatusHidden      = "hidden"      // hidden by an operator; not served
)

// ValidStatus reports whether s is a known status.
func ValidStatus(s string) bool {
	return s == StatusListed || s == StatusQuarantined || s == StatusHidden
}

var (
	ErrNotFound  = errors.New("store: not found")
	ErrGone      = errors.New("store: deleted")
	ErrForbidden = errors.New("store: manage token does not match")
)

// Summary holds the public columns of a submission. Optional columns use
// their zero value for NULL.
type Summary struct {
	ID                 string
	ReceivedAt         time.Time
	Status             string
	SKU                string
	GPUsPerNode        int
	Nodes              int
	HostDigest         string // server re-keyed
	FabricDigest       string // server re-keyed
	NCCLVersion        string
	Driver             string
	CPUModel           string // display name; empty when the submitter hid it
	CPUSockets         int
	CPUCores           int     // physical cores across all sockets
	MemoryBytes        int64   // 0 when the submitter hid it
	AllReducePeakBusBW float64 // GB/s, recomputed by the server from rows
}

// Result is a Summary plus the stored document: redacted, with every
// digest re-keyed by the server.
type Result struct {
	Summary
	Payload json.RawMessage
}

// Private holds the operator-only columns of a submission.
type Private struct {
	ManageTokenHash string // never returned by reads
	CheckFailures   []string
	// PrivateDigests maps each public digest ID to HMAC(root pepper, client
	// digest), so public IDs can be recomputed when the display key rotates.
	PrivateDigests map[string]string
}

// NewSubmission is everything written for one submission.
type NewSubmission struct {
	Result
	PayloadDigest string
	Private       Private
}

// AdminRecord is the operator view of a submission.
type AdminRecord struct {
	Result        // Payload is only set by AdminGet
	PayloadDigest string
	Private       Private // ManageTokenHash left empty
}

// ListFilter selects listed submissions, newest first.
type ListFilter struct {
	// Every filter is optional; the zero value matches everything.
	SKU            string
	Nodes          int
	CPU            string // exact Summary.CPUModel
	MinMemoryBytes int64
	Sort           Sort
	Limit          int
}

// Sort orders a list.
type Sort string

// List orders. The zero value is SortNewest.
const (
	SortNewest Sort = ""
	SortBusBW  Sort = "busbw" // all_reduce peak, highest first
)

// Page is one page of a list and the number of results matching its filter.
type Page struct {
	Items []Summary
	Total int
}

// SKUCount is the number of listed submissions for one SKU.
type SKUCount struct {
	SKU   string
	Count int
}

// Public is what the internet-facing listener may do.
type Public interface {
	// Create stores s. If a submission with the same PayloadDigest exists,
	// it replaces that submission's manage token hash instead and returns
	// its id and status with created=false.
	Create(ctx context.Context, s *NewSubmission) (id, status string, created bool, err error)
	// Get returns a listed or quarantined submission; ErrGone if deleted.
	Get(ctx context.Context, id string) (*Result, error)
	// List returns listed submissions only.
	List(ctx context.Context, f ListFilter) (Page, error)
	// CPUs returns the CPU names of listed submissions that share one,
	// most common first.
	CPUs(ctx context.Context) ([]string, error)
	// SKUs counts listed submissions per SKU.
	SKUs(ctx context.Context) ([]SKUCount, error)
	// Rank compares busbw against the all_reduce peaks of listed results
	// with the same SKU and node count, excluding excludeID. It returns how
	// many are <= busbw and how many there are in total.
	Rank(ctx context.Context, sku string, nodes int, busbw float64, excludeID string) (atOrBelow, total int, err error)
	// DeleteByOwner deletes a submission whose manage token hashes to
	// tokenHash, leaving a tombstone.
	DeleteByOwner(ctx context.Context, id, tokenHash string) error
	Ping(ctx context.Context) error
}

// Admin is what the operator-only listener may do. Every mutation is
// recorded in admin_actions.
type Admin interface {
	AdminList(ctx context.Context, status string, limit int) ([]AdminRecord, error)
	AdminGet(ctx context.Context, id string) (*AdminRecord, error)
	SetStatus(ctx context.Context, id, status, actor, reason string) error
	AdminDelete(ctx context.Context, id, actor, reason string) error
}

// Store is implemented by Postgres and Memory.
type Store interface {
	Public
	Admin
}

// ActorOwner is the tombstone actor for deletions by the submitter.
const ActorOwner = "owner"
