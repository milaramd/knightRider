// Package events is the in-process pub/sub that feeds SSE. Jobs run inside
// the rodi-api process, so no LISTEN/NOTIFY is needed; events are also
// persisted (store.AppendEvent) so a reconnecting client can replay from
// Last-Event-ID.
package events

import (
	"encoding/json"
	"sync"
	"time"
)

// Event types sent over SSE (the `event:` field).
const (
	JobQueued        = "job.queued"
	JobProgress      = "job.progress"
	JobFailed        = "job.failed"
	MediaStored      = "media.stored"
	TyreDecoded      = "tyre.decoded"    // data: rodi.tyre.v1 + wheel_pos
	TreadMeasured    = "tread.measured"  // data: rodi.tread.v1 + wheel_pos
	DamageProposed   = "damage.proposed" // data: intake damage
	DamageUpdated    = "damage.updated"  // human confirm/reject/edit
	IntakeReady      = "intake.ready"    // data: rodi.intake.v1 summary
	ReportReady      = "report.ready"    // data: {kind, html_url, pdf_url}
	InspectionStatus = "inspection.status"
)

type Event struct {
	ID           int64           `json:"id"`
	Type         string          `json:"type"`
	InspectionID string          `json:"inspection_id"`
	At           time.Time       `json:"at"`
	Data         json.RawMessage `json:"data"`
}

type Broker struct {
	mu   sync.Mutex
	subs map[string]map[chan Event]struct{}
}

func NewBroker() *Broker { return &Broker{subs: map[string]map[chan Event]struct{}{}} }

// Subscribe returns a buffered channel of events for one inspection and a
// cancel func. Slow subscribers drop events (they can replay from the DB).
func (b *Broker) Subscribe(inspectionID string) (<-chan Event, func()) {
	ch := make(chan Event, 64)
	b.mu.Lock()
	if b.subs[inspectionID] == nil {
		b.subs[inspectionID] = map[chan Event]struct{}{}
	}
	b.subs[inspectionID][ch] = struct{}{}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		if _, ok := b.subs[inspectionID][ch]; ok {
			delete(b.subs[inspectionID], ch)
			close(ch)
		}
		if len(b.subs[inspectionID]) == 0 {
			delete(b.subs, inspectionID)
		}
		b.mu.Unlock()
	}
}

func (b *Broker) Publish(e Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subs[e.InspectionID] {
		select {
		case ch <- e:
		default:
		}
	}
}
