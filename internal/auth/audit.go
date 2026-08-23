package auth

import (
	"sync"

	"config-center/internal/utils"
	"config-center/pkg/types"
)

// AccessEvent records one API operation for the access audit log. Unlike the
// config change history (which tracks value diffs and lives in the store),
// this trail tracks who called which endpoint when — the security audit view.
type AccessEvent struct {
	ID        string `json:"id"`
	Token     string `json:"token"`   // masked token fingerprint, not the raw value
	Subject   string `json:"subject"` // token description or app scope
	Method    string `json:"method"`
	Path      string `json:"path"`
	Status    int    `json:"status"`
	Operator  string `json:"operator"`   // app+env acted on, if known
	Outcome   string `json:"outcome"`    // "ok" / "denied" / "error"
	CreatedAt string `json:"created_at"` // RFC3339
}

// Audit is a bounded in-memory access log. It keeps the most recent capacity
// events per process; older events roll off. It is observability data only and
// is not persisted — the durable record of config mutations is the change
// history in the store.
type Audit struct {
	mu       sync.Mutex
	events   []AccessEvent
	capacity int
}

// NewAudit returns an Audit retaining the last capacity events.
func NewAudit(capacity int) *Audit {
	if capacity <= 0 {
		capacity = 1000
	}
	return &Audit{capacity: capacity}
}

// Record appends an access event. The oldest event is dropped when at capacity.
func (a *Audit) Record(e AccessEvent) {
	if e.ID == "" {
		e.ID = utils.NewID()
	}
	if e.CreatedAt == "" {
		e.CreatedAt = utils.FormatTime(utils.Now())
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.events = append(a.events, e)
	if len(a.events) > a.capacity {
		a.events = a.events[len(a.events)-a.capacity:]
	}
}

// Recent returns the last n access events (newest last), capped at capacity.
func (a *Audit) Recent(n int) []AccessEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	if n <= 0 || n > len(a.events) {
		n = len(a.events)
	}
	out := make([]AccessEvent, n)
	copy(out, a.events[len(a.events)-n:])
	return out
}

// Count returns the number of retained events.
func (a *Audit) Count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.events)
}

// MaskToken returns a non-reversible fingerprint of a token for logging. It
// delegates to types.MaskToken so the listing and audit views share one masking
// format; the masked value is intentionally not reversible into the credential.
func MaskToken(token string) string {
	return types.MaskToken(token)
}

// AuditRequest describes a request outcome for RecordFromHTTP.
type AuditRequest struct {
	Subject  Subject
	Method   string
	Path     string
	Status   int
	Operator string
	Outcome  string
}

// RecordFromHTTP is a convenience wrapper that builds an AccessEvent from a
// resolved subject and HTTP metadata.
func (a *Audit) RecordFromHTTP(ar AuditRequest) {
	a.Record(AccessEvent{
		Token:    MaskToken(ar.Subject.Token),
		Subject:  ar.Subject.Description,
		Method:   ar.Method,
		Path:     ar.Path,
		Status:   ar.Status,
		Operator: ar.Operator,
		Outcome:  ar.Outcome,
	})
}
