package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/marcel/rodi-vision/internal/schema"
)

func TestL5Routes(t *testing.T) {
	t.Setenv("RODI_L5_OUT", t.TempDir())
	h := (&Server{}).Handler()
	in := schema.NewIntake("x", "x.mp4")
	in.OK = true
	in.Damages = []schema.Damage{{N: 1, Part: "BUMPER_REAR", Side: schema.Right, Type: schema.Dent, Status: schema.Confirmed, Source: "MANUAL"}}
	b, _ := json.Marshal(in)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/l5/sheet", bytes.NewReader(b)))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Paragolpes trasero derecha") {
		t.Fatalf("sheet: %d %.200s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/l5/finalize", bytes.NewReader(b)))
	var out schema.Intake
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &out) != nil || !strings.Contains(out.SummaryES, "1 desperfecto") {
		t.Fatalf("finalize: %d %s", rec.Code, rec.Body.String())
	}
	body, _ := json.Marshal(map[string]any{"checkin": in, "checkout": in})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/l5/compare", bytes.NewReader(body)))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"existing":[{`) {
		t.Fatalf("compare: %d %s", rec.Code, rec.Body.String())
	}
	for _, p := range []string{"/api/v1/l5/files/../secret", "/api/v1/l5/files/nope.json"} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", p, nil))
		if rec.Code == http.StatusOK {
			t.Errorf("%s served", p)
		}
	}
}
