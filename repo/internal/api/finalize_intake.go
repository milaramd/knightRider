package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/marcel/rodi-vision/internal/events"
	"github.com/marcel/rodi-vision/internal/intake"
	"github.com/marcel/rodi-vision/internal/schema"
	"github.com/marcel/rodi-vision/internal/store"
)

// Integration glue between L4 finalize and the L5 intake sheet (the
// TODO(L5) that L4 left in finalize).
//
// POST /api/v1/inspections/{id}/finalize takes an optional JSON body
//
//	{"intake": <rodi.intake.v1>}   // the reviewed intake from the L5 review UI
//
// and freezes, next to the CUSTOMER report, an INTAKE version. Source of the
// intake, first match wins:
//  1. the reviewed intake in the body (sent only when the device holds review
//     edits it could not store), reconciled with the DB: a damage whose id is
//     no longer stored (a re-analysis replaced the PENDING proposals) is
//     dropped, stored damages the draft lacks are added (minus REJECTED),
//     an id-less damage whose client_id is stored is that row (the POST was
//     stored but its answer never reached the draft), other id-less damages
//     (added by hand on the device, POST not yet stored) stay, and walk/video come from the latest raw analysis (report kind ANALYSIS)
//     when there is one;
//  2. the review stored in the DB: the damage rows (AI proposals as reviewed
//     plus the receptionist's hand-added ones, minus REJECTED) and the
//     single-take damage video, with walk/video from the raw walk-around
//     analysis (report kind ANALYSIS). Used when the device holds no unsynced
//     review, which is the normal case now that every edit is stored
//     (damages.go). An analysis that found nothing gives a "sin daños" sheet;
//  3. otherwise (no damage, no damage video, no analysis) none: the latest
//     stored INTAKE (if any) is returned unchanged and nothing new is saved.
//     Without an analysis we never invent an empty "sin daños" sheet.
//
// The raw analysis is never served as the sheet: the routes below read INTAKE
// only, which exists once finalize froze a reviewed intake.
//
// Staff routes (not public; the customer link only shows the tyre report):
//
//	GET /api/v1/inspections/{id}/intake        latest stored rodi.intake.v1
//	GET /api/v1/inspections/{id}/intake.html   RODI-style intake sheet
//	GET /api/v1/inspections/{id}/intake.pdf    same via Gotenberg (503 without it)

type finalizeBody struct {
	Intake *schema.Intake `json:"intake"`
}

func (s *Server) registerIntakeDocs(mux *http.ServeMux) {
	for _, f := range []string{"", ".html", ".pdf"} {
		f := f
		mux.HandleFunc("GET /api/v1/inspections/{id}/intake"+f, s.needDB(func(w http.ResponseWriter, r *http.Request) {
			agg, err := s.Store.GetAggregate(r.Context(), r.PathValue("id"))
			if err != nil {
				writeErr(w, 404, err)
				return
			}
			b, ok := agg.Reports["INTAKE"]
			if !ok {
				writeErr(w, 404, errors.New("no intake sheet for this inspection yet (finalize with a reviewed intake)"))
				return
			}
			var in schema.Intake
			if err := json.Unmarshal(b, &in); err != nil {
				writeErr(w, 500, err)
				return
			}
			s.writeIntake(w, r, &in, f)
		}))
	}
}

// readFinalizeBody accepts an empty body (L4-only finalize, as before).
func readFinalizeBody(r *http.Request) (*schema.Intake, error) {
	b, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return nil, nil
	}
	var body finalizeBody
	if err := json.Unmarshal(b, &body); err != nil {
		return nil, err
	}
	if body.Intake != nil && body.Intake.Schema != schema.IntakeV1 {
		return nil, errors.New("intake: not a rodi.intake.v1 document")
	}
	return body.Intake, nil
}

// finalizeIntake returns the intake to freeze (nil when there is nothing new)
// and the previously stored one, if any.
func intakeForFinalize(agg *store.Aggregate, reviewed *schema.Intake) (fresh, stored *schema.Intake, err error) {
	if b, ok := agg.Reports["INTAKE"]; ok {
		var in schema.Intake
		if json.Unmarshal(b, &in) == nil {
			stored = &in
		}
	}
	switch {
	case reviewed != nil:
		if fresh, err = reconcileReviewed(agg, reviewed); err != nil {
			return nil, stored, err
		}
	case len(agg.Damages) > 0 || agg.DamageVideo != nil || agg.Reports["ANALYSIS"] != nil:
		fresh = schema.NewIntake(agg.ID, "")
		var analysis schema.Intake
		if b, ok := agg.Reports["ANALYSIS"]; ok && json.Unmarshal(b, &analysis) == nil {
			fresh = &analysis // keep walk/video from the last analysis
		} else if stored != nil {
			cp := *stored
			fresh = &cp
		}
		fresh.DamageVideo = agg.DamageVideo
		fresh.Damages = make([]schema.Damage, 0, len(agg.Damages))
		for _, raw := range agg.Damages {
			var d schema.Damage
			if err := json.Unmarshal(raw, &d); err != nil {
				return nil, stored, err
			}
			if d.Status == schema.Rejected { // discarded in the review: not on the sheet
				continue
			}
			fresh.Damages = append(fresh.Damages, d)
		}
	}
	if fresh != nil {
		if fresh.Element == "" {
			fresh.Element = agg.ID
		}
		if fresh.Vehicle.Plate == nil && agg.Plate != "" {
			p := agg.Plate
			fresh.Vehicle.Plate = &p
		}
		fresh.OK = true
	}
	return fresh, stored, nil
}

// reconcileReviewed makes the DB the source of truth for every damage that
// has a server id: a device draft saved before a re-analysis still carries the
// deleted proposals (dead ids) and the previous video's walk, and must not
// freeze them on the sheet. The draft's copy of a surviving row wins: the draft
// is only sent when some of its edits failed to reach the server.
func reconcileReviewed(agg *store.Aggregate, reviewed *schema.Intake) (*schema.Intake, error) {
	out := *reviewed
	rows := make(map[string]schema.Damage, len(agg.Damages))
	byClient := map[string]string{} // client_id → stored id
	order := make([]string, 0, len(agg.Damages))
	for _, raw := range agg.Damages {
		var d schema.Damage
		if err := json.Unmarshal(raw, &d); err != nil {
			return nil, err
		}
		if d.ID != "" {
			rows[d.ID] = d
			order = append(order, d.ID)
			if d.ClientID != "" {
				byClient[d.ClientID] = d.ID
			}
		}
	}
	seen := map[string]bool{}
	out.Damages = make([]schema.Damage, 0, len(reviewed.Damages)+len(order))
	for _, d := range reviewed.Damages {
		if d.ID == "" && d.ClientID != "" {
			// Added by hand on the device and stored, but the POST's answer never
			// reached the draft: it is that row, not a new damage.
			d.ID = byClient[d.ClientID]
		}
		if d.ID != "" {
			if _, ok := rows[d.ID]; !ok || seen[d.ID] {
				continue // deleted by a re-analysis (or listed twice): stale
			}
			seen[d.ID] = true
		}
		out.Damages = append(out.Damages, d)
	}
	for _, id := range order {
		if d := rows[id]; !seen[id] && d.Status != schema.Rejected {
			out.Damages = append(out.Damages, d)
		}
	}
	dropLoneGroups(out.Damages)
	var analysis schema.Intake
	if b, ok := agg.Reports["ANALYSIS"]; ok && json.Unmarshal(b, &analysis) == nil {
		out.Walk, out.Video = analysis.Walk, analysis.Video
	}
	return &out, nil
}

// dropLoneGroups clears a "same incident" group left with a single member
// (its other damages were dropped as stale).
func dropLoneGroups(ds []schema.Damage) {
	n := map[string]int{}
	for _, d := range ds {
		if d.GroupID != nil {
			n[*d.GroupID]++
		}
	}
	for i := range ds {
		if g := ds[i].GroupID; g != nil && n[*g] < 2 {
			ds[i].GroupID = nil
		}
	}
}

// saveIntake renumbers + summarises (intake.Finalize), stores a new INTAKE
// version and emits report.ready {kind: INTAKE}.
func (s *Server) saveIntake(ctx context.Context, id string, in *schema.Intake) (int, error) {
	z, err := schema.Zones()
	if err != nil {
		return 0, err
	}
	intake.Finalize(z, in)
	v, err := s.Store.SaveReport(ctx, id, "INTAKE", in)
	if err != nil {
		return 0, err
	}
	data, _ := json.Marshal(map[string]any{"kind": "INTAKE", "version": v,
		"html_url": "/api/v1/inspections/" + id + "/intake.html"})
	ev := events.Event{Type: events.ReportReady, InspectionID: id, Data: data}
	if eid, err := s.Store.AppendEvent(ctx, ev, "api"); err == nil {
		ev.ID = eid
	}
	if s.Broker != nil {
		s.Broker.Publish(ev)
	}
	return v, nil
}

func (s *Server) writeIntake(w http.ResponseWriter, r *http.Request, in *schema.Intake, format string) {
	sh := intake.NewSheet(l5Dir())
	sh.ImageBase = "/api/v1/l5/files/"
	switch format {
	case ".html":
		var b bytes.Buffer
		if err := sh.HTML(r.Context(), &b, in); err != nil {
			writeErr(w, 500, err)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(b.Bytes())
	case ".pdf":
		var b bytes.Buffer
		if err := sh.PDF(r.Context(), &b, in); err != nil {
			code := 502
			if strings.Contains(err.Error(), "RODI_GOTENBERG_URL not set") {
				code = 503
			}
			writeErr(w, code, err)
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Content-Disposition", `inline; filename="hoja-recepcion.pdf"`)
		_, _ = w.Write(b.Bytes())
	default:
		writeJSON(w, 200, in)
	}
}
