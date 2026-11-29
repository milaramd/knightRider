package api

// Check-out stored in the DB. A check-out is an inspection of kind CHECKOUT
// pointing at the finished check-in of the same car (checkin_id); the
// receptionist records only its walk-around, and the comparison with the
// check-in is computed here and stored as report kind COMPARE.
//
//	GET /api/v1/vehicles/{plate}/inspections  {plate, inspections: [store.VehicleInspection]} newest first
//	GET /api/v1/inspections/{id}/compare      rodi.compare.v1 (check-out id)

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/marcel/rodi-vision/internal/events"
	"github.com/marcel/rodi-vision/internal/intake"
	"github.com/marcel/rodi-vision/internal/schema"
	"github.com/marcel/rodi-vision/internal/store"
)

func (s *Server) vehicleInspections(w http.ResponseWriter, r *http.Request) {
	plate := store.NormalizePlate(r.PathValue("plate"))
	if plate == "" {
		writeErr(w, 400, fmt.Errorf("plate required"))
		return
	}
	rows, err := s.Store.ListVehicleInspections(r.Context(), plate)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	if rows == nil {
		rows = []store.VehicleInspection{}
	}
	writeJSON(w, 200, map[string]any{"plate": plate, "inspections": rows})
}

// Compare error codes: the UI shows its own text for each.
const (
	cmpNotCheckout      = "NOT_CHECKOUT"
	cmpNoCheckin        = "NO_CHECKIN"
	cmpNoWalkaround     = "NO_WALKAROUND"         // the check-out has no analysed walk-around yet
	cmpNoCheckinWalk    = "NO_CHECKIN_WALKAROUND" // the check-in has none
	cmpInspectionAbsent = "NOT_FOUND"

	// finalizeCheckout: POST finalize on a check-out (no customer report for it).
	finalizeCheckout = "CHECKOUT_NO_REPORT"
)

func writeCode(w http.ResponseWriter, status int, code string, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error(), "code": code})
}

// reviewedIntake is the inspection's damage record for the comparison: the
// frozen reviewed sheet (INTAKE) while it is current, otherwise the
// walk-around analysis with the stored review rows (REJECTED left out). nil:
// no walk-around analysed and no damage recorded yet.
func reviewedIntake(agg *store.Aggregate) (*schema.Intake, error) {
	if b, ok := agg.Reports["INTAKE"]; ok && intakeCurrent(agg) {
		var in schema.Intake
		if err := json.Unmarshal(b, &in); err != nil {
			return nil, err
		}
		if in.Element == "" {
			in.Element = agg.ID
		}
		return &in, nil
	}
	if _, ok := agg.Reports["ANALYSIS"]; !ok && len(agg.Damages) == 0 {
		return nil, nil
	}
	fresh, _, err := intakeForFinalize(agg, nil)
	return fresh, err
}

// rejectedDamages: the review rows of agg the receptionist rejected and that
// are not already in its record in. The comparer never matches them; it only
// notes on a new check-out damage that it resembles a proposal rejected at
// check-in (similar_rejected), so the receptionist can judge a false alarm.
func rejectedDamages(agg *store.Aggregate, in *schema.Intake) ([]schema.Damage, error) {
	have := map[string]bool{}
	for _, d := range in.Damages {
		if d.ID != "" {
			have[d.ID] = true
		}
	}
	var out []schema.Damage
	for _, raw := range agg.Damages {
		var d schema.Damage
		if err := json.Unmarshal(raw, &d); err != nil {
			return nil, err
		}
		if d.Status == schema.Rejected && (d.ID == "" || !have[d.ID]) {
			out = append(out, d)
		}
	}
	return out, nil
}

// intakeCurrent: the frozen INTAKE still is the review. It is not when the
// stored review changed after it was frozen (the receptionist went back to the
// review after Deliver, or a re-analysis replaced the proposals): the DB rows
// are then newer than the sheet. Without a stored review (no rows, video or
// analysis) the frozen sheet is all there is. A frozen sheet can hold more than
// the rows (a device draft whose edits never reached the server was sent at
// finalize), so it is kept while nothing changed since.
func intakeCurrent(agg *store.Aggregate) bool {
	if len(agg.Damages) == 0 && agg.DamageVideo == nil && agg.Reports["ANALYSIS"] == nil {
		return true
	}
	return agg.IntakeAt != nil && (agg.ReviewAt == nil || !agg.IntakeAt.Before(*agg.ReviewAt))
}

// GET /api/v1/inspections/{id}/compare: check-out {id} against its check-in.
// Each call recomputes from the current review and stores a new COMPARE
// version (which also ends the check-out, like the customer report ends a
// check-in).
func (s *Server) compareInspection(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	co, err := s.Store.GetAggregate(r.Context(), id)
	if err != nil {
		writeCode(w, 404, cmpInspectionAbsent, fmt.Errorf("inspection %s not found", id))
		return
	}
	if co.Kind != "CHECKOUT" {
		writeCode(w, 422, cmpNotCheckout, fmt.Errorf("inspection %s is a %s: compare runs on a check-out", id, co.Kind))
		return
	}
	if co.CheckinID == nil {
		writeCode(w, 422, cmpNoCheckin, fmt.Errorf("check-out %s has no check-in linked", id))
		return
	}
	ci, err := s.Store.GetAggregate(r.Context(), *co.CheckinID)
	if err != nil {
		writeCode(w, 404, cmpNoCheckin, fmt.Errorf("check-in %s not found", *co.CheckinID))
		return
	}
	coIn, err := reviewedIntake(co)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	if coIn == nil {
		writeCode(w, 422, cmpNoWalkaround, fmt.Errorf("check-out %s has no analysed walk-around yet", id))
		return
	}
	ciIn, err := reviewedIntake(ci)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	if ciIn == nil {
		writeCode(w, 422, cmpNoCheckinWalk, fmt.Errorf("check-in %s has no walk-around or damage record", ci.ID))
		return
	}
	rej, err := rejectedDamages(ci, ciIn)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	ciIn.Damages = append(ciIn.Damages, rej...)
	cmp, err := intake.NewComparer().Compare(r.Context(), ciIn, coIn)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	v, err := s.Store.SaveReport(r.Context(), id, "COMPARE", cmp)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	s.emit(r.Context(), id, events.ReportReady, map[string]any{"kind": "COMPARE", "version": v,
		"html_url": "/api/v1/inspections/" + id + "/compare"})
	writeJSON(w, 200, cmp)
}
