package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/marcel/rodi-vision/internal/calib"
)

func postMultipart(t *testing.T, url string, fields map[string]string, files ...string) *http.Response {
	t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	for _, name := range files {
		fw, _ := mw.CreateFormFile("file", name)
		_, _ = fw.Write([]byte("\xff\xd8 fake"))
	}
	mw.Close()
	res, err := http.Post(url, mw.FormDataContentType(), &b)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func zipNames(t *testing.T, res *http.Response) []string {
	t.Helper()
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, f := range zr.File {
		out = append(out, f.Name)
	}
	sort.Strings(out)
	return out
}

func TestCalibRoutes(t *testing.T) {
	cs, err := calib.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer((&Server{Calib: cs}).Handler())
	defer ts.Close()

	res := postMultipart(t, ts.URL+"/api/v1/calib/l3/photo", map[string]string{
		"tyre": "t01", "method": "coin", "operator": "Marcel", "pass": "1", "zone": "INNER", "gauge_mm": "4,2",
	}, "photo.jpg")
	if res.StatusCode != 201 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("photo: %d %s", res.StatusCode, b)
	}
	var up struct {
		Summary calibSummary `json:"summary"`
	}
	_ = json.NewDecoder(res.Body).Decode(&up)
	res.Body.Close()
	if up.Summary.L3 == nil || up.Summary.L3.Photos != 1 || up.Summary.L3.Labelled != 1 {
		t.Fatalf("summary %+v", up.Summary.L3)
	}
	if res = postMultipart(t, ts.URL+"/api/v1/calib/l3/photo", map[string]string{"tyre": "t01", "method": "laser", "operator": "x", "pass": "1", "zone": "INNER"}, "p.jpg"); res.StatusCode != 400 {
		t.Errorf("bad method: %d", res.StatusCode)
	}
	res.Body.Close()
	// Same groove again from another phone under the same name: 409, unless retake=1.
	same := map[string]string{"tyre": "t01", "method": "coin", "operator": "Marcel", "pass": "1", "zone": "INNER"}
	if res = postMultipart(t, ts.URL+"/api/v1/calib/l3/photo", same, "photo.jpg"); res.StatusCode != http.StatusConflict {
		t.Errorf("duplicate first shot: %d", res.StatusCode)
	}
	res.Body.Close()
	same["retake"] = "1"
	if res = postMultipart(t, ts.URL+"/api/v1/calib/l3/photo", same, "photo.jpg"); res.StatusCode != 201 {
		t.Errorf("retake: %d", res.StatusCode)
	}
	res.Body.Close()
	res, _ = http.Post(ts.URL+"/api/v1/calib/l3/timing", "application/json",
		strings.NewReader(`{"tyre":"t01","method":"coin","operator":"Marcel","pass":1,"seconds":30,"retakes":0}`))
	if res.StatusCode != 201 {
		t.Errorf("timing: %d", res.StatusCode)
	}
	res.Body.Close()
	res = postMultipart(t, ts.URL+"/api/v1/calib/l2", map[string]string{"element": "s01", "size": "205/55 R16", "load_speed": "91V", "dot": "3423"}, "size.jpg", "dot.jpg")
	if res.StatusCode != 201 {
		t.Errorf("l2: %d", res.StatusCode)
	}
	res.Body.Close()
	// Another phone saving onto s01: 409 unless it asks to replace.
	res = postMultipart(t, ts.URL+"/api/v1/calib/l2", map[string]string{"element": "s01", "size": "195/65 R15"}, "size.jpg")
	if res.StatusCode != http.StatusConflict {
		t.Errorf("l2 onto existing: %d, want 409", res.StatusCode)
	}
	res.Body.Close()
	for _, c := range []struct{ path, want string }{{"/api/v1/calib/l3/tyre", "t02"}, {"/api/v1/calib/l3/tyre", "t03"}, {"/api/v1/calib/l2/element", "s02"}} {
		res, _ = http.Post(ts.URL+c.path, "application/json", nil)
		var id struct{ ID string }
		_ = json.NewDecoder(res.Body).Decode(&id)
		res.Body.Close()
		if res.StatusCode != 201 || id.ID != c.want {
			t.Errorf("%s: %d %q, want %s", c.path, res.StatusCode, id.ID, c.want)
		}
	}

	res, _ = http.Get(ts.URL + "/api/v1/calib/l3.zip")
	if ct := res.Header.Get("Content-Type"); ct != "application/zip" {
		t.Errorf("content type %q", ct)
	}
	if got := strings.Join(zipNames(t, res), " "); got != "calib-data/labels.csv calib-data/t01/coin/marcel/p1_inner.jpg calib-data/timing.csv" {
		t.Errorf("l3.zip: %s", got)
	}
	res, _ = http.Get(ts.URL + "/api/v1/calib/l2.zip")
	if got := strings.Join(zipNames(t, res), " "); got != "l2-photos/labels.csv l2-photos/s01/s01-1-size.jpg l2-photos/s01/s01-2-dot.jpg" {
		t.Errorf("l2.zip: %s", got)
	}

	// No store configured: 503, not a panic.
	ts2 := httptest.NewServer((&Server{}).Handler())
	defer ts2.Close()
	res, _ = http.Get(ts2.URL + "/api/v1/calib/summary")
	if res.StatusCode != 503 {
		t.Errorf("no store: %d", res.StatusCode)
	}
	res.Body.Close()
}
