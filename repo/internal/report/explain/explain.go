// Package explain is the optional, fail-closed LLM rephrase layer for L4
// (from option C). The rule engine (package report) decides every claim and
// number; a Rephraser may only reword a sentence, and Check (guard.go) rejects
// any candidate that adds/drops/changes a number, unit, claim, position,
// negation, brand, link or language. On rejection or any LLM error the
// template sentence is kept, so the report is identical to LLM-off.
//
// Never used by rodi-grade (graded output must be reproducible). Enabled in
// the API only when RODI_LLM_URL is set (RephraserFromEnv).
package explain

import (
	"context"

	"github.com/marcel/rodi-vision/internal/schema"
)

// Report rewrites rep's recommendation texts in place (es and ca) through
// ConstrainedRephrase and returns one audit row per attempt. rep.SummaryES is
// left untouched (it is built from numbers only).
func Report(ctx context.Context, r Rephraser, rep *schema.Report) []RephraseAudit {
	if r == nil || rep == nil {
		return nil
	}
	var audit []RephraseAudit
	for i := range rep.Recommendations {
		rc := &rep.Recommendations[i]
		var a RephraseAudit
		rc.TextES, a = ConstrainedRephrase(ctx, r, "es", rc.Code, rc.TextES)
		audit = append(audit, a)
		if rc.TextCA != "" {
			rc.TextCA, a = ConstrainedRephrase(ctx, r, "ca", rc.Code, rc.TextCA)
			audit = append(audit, a)
		}
	}
	return audit
}
