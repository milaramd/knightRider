package api

// L5 review on the server: the receptionist's hand-added damages and every
// edit of the review screen (status, part/side/position, type, description,
// photo, incident group) are stored as damages rows, so the intake sheet built
// at finalize from the DB is the reviewed one on any device.
//
//	POST  /api/v1/inspections/{id}/damages        rodi.intake.v1 damage → stored damage (id, n)
//	PATCH /api/v1/inspections/{id}/damages/{did}  store.DamagePatch     → stored damage
//
// A hand-added damage is emitted as damage.proposed (same payload as an AI
// proposal, source MANUAL); an edit as damage.updated {id, patch, damage}.

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/marcel/rodi-vision/internal/events"
	"github.com/marcel/rodi-vision/internal/intake"
	"github.com/marcel/rodi-vision/internal/schema"
	"github.com/marcel/rodi-vision/internal/store"
)

func validSide(s schema.Side) bool {
	switch s {
	case schema.Left, schema.Right, schema.Center, schema.Both:
		return true
	}
	return false
}

func validStatus(s schema.DamageStatus) bool {
	switch s {
	case schema.Pending, schema.Confirmed, schema.Rejected:
		return true
	}
	return false
}

// checkDamage validates part/side/type against the zone catalog.
func checkDamage(z *schema.ZoneCatalog, part *string, side *schema.Side, typ *schema.DamageType) error {
	if part != nil {
		if _, ok := z.Part(*part); !ok {
			return fmt.Errorf("unknown part %q", *part)
		}
	}
	if side != nil && !validSide(*side) {
		return fmt.Errorf("bad side %q", *side)
	}
	if typ != nil {
		if _, ok := z.DamageTypes[string(*typ)]; !ok {
			return fmt.Errorf("unknown damage type %q", *typ)
		}
	}
	return nil
}

// POST /api/v1/inspections/{id}/damages: a damage the receptionist added by
// hand. Source is always MANUAL, status defaults to CONFIRMED (she saw it);
// zone label and description are filled from the catalog when missing, and
// the diagram point from the part anchor unless the tap gave one.
// Idempotent by client_id (the device's key for the damage): a repeated POST
// with a client_id already stored answers 200 with that row and inserts nothing.
func (s *Server) addDamage(w http.ResponseWriter, r *http.Request) {
	var d schema.Damage
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&d); err != nil {
		writeErr(w, 400, err)
		return
	}
	z, err := schema.Zones()
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	if d.Side == "" {
		d.Side = schema.Center
	}
	if d.Type == "" {
		d.Type = schema.Other
	}
	if err := checkDamage(z, &d.Part, &d.Side, &d.Type); err != nil {
		writeErr(w, 422, err)
		return
	}
	if len(d.ClientID) > 64 {
		writeErr(w, 422, errors.New("client_id: at most 64 characters"))
		return
	}
	if d.Status == "" {
		d.Status = schema.Confirmed
	}
	if !validStatus(d.Status) {
		writeErr(w, 422, fmt.Errorf("bad status %q", d.Status))
		return
	}
	id := r.PathValue("id")
	if _, err := s.Store.GetAggregate(r.Context(), id); err != nil {
		writeErr(w, 404, fmt.Errorf("inspection %s not found", id))
		return
	}
	d.ID, d.N, d.Source, d.Confidence = "", 0, "MANUAL", 1
	if d.Position != nil && *d.Position == "" {
		d.Position = nil
	}
	if d.TEndS < d.TStartS {
		d.TEndS = d.TStartS
	}
	tap := d.Diagram
	label := d.ZoneLabelES
	intake.FillDerived(z, &d)
	if tap != nil {
		d.Diagram = tap
	}
	if label != "" {
		d.ZoneLabelES = label
	}
	if d.Evidence != nil && d.Evidence.FrameTS == 0 {
		d.Evidence.FrameTS = d.TStartS
	}
	did, created, err := s.Store.AddDamage(r.Context(), id, d)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	stored, err := s.Store.GetDamage(r.Context(), id, did)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	if !created { // a retry of a POST already stored (same client_id): nothing new
		writeJSON(w, 200, stored)
		return
	}
	s.emit(r.Context(), id, events.DamageProposed, stored)
	writeJSON(w, 201, stored)
}

// PATCH /api/v1/inspections/{id}/damages/{did}: one review edit. Changing the
// part, side or position without a zone_label_es relabels the damage from the
// catalog (and re-anchors it on the diagram unless a diagram point is sent).
func (s *Server) patchDamage(w http.ResponseWriter, r *http.Request) {
	var p store.DamagePatch
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&p); err != nil {
		writeErr(w, 400, err)
		return
	}
	z, err := schema.Zones()
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	if err := checkDamage(z, p.Part, p.Side, p.Type); err != nil {
		writeErr(w, 422, err)
		return
	}
	if p.Status != nil && !validStatus(*p.Status) {
		writeErr(w, 422, fmt.Errorf("bad status %q", *p.Status))
		return
	}
	if p.Evidence != nil && p.Evidence.MediaURL != nil && strings.TrimSpace(*p.Evidence.MediaURL) == "" {
		writeErr(w, 422, errors.New("evidence.media_url must not be empty"))
		return
	}
	id, did := r.PathValue("id"), r.PathValue("did")
	if (p.Part != nil || p.Side != nil || p.Position != nil) && (p.ZoneLabelES == nil || p.Diagram == nil) {
		cur, err := s.Store.GetDamage(r.Context(), id, did)
		if err != nil {
			s.storeErr(w, err)
			return
		}
		next := *cur
		if p.Part != nil {
			next.Part = *p.Part
		}
		if p.Side != nil {
			next.Side = *p.Side
		}
		pos := ""
		if p.Position != nil {
			pos = *p.Position
		} else if cur.Position != nil {
			pos = *cur.Position
		}
		if p.ZoneLabelES == nil {
			if l, err := z.Label(next.Part, next.Side, pos); err == nil {
				p.ZoneLabelES = &l
			}
		}
		if p.Diagram == nil && (p.Part != nil || p.Side != nil) {
			if a, ok := z.Anchor(next.Part, next.Side); ok {
				p.Diagram = &a
			}
		}
	}
	p.Actor = "receptionist"
	if err := s.Store.PatchDamage(r.Context(), id, did, p); err != nil {
		s.storeErr(w, err)
		return
	}
	d, err := s.Store.GetDamage(r.Context(), id, did)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	s.emit(r.Context(), id, events.DamageUpdated, map[string]any{"id": did, "patch": p, "damage": d})
	writeJSON(w, 200, d)
}
