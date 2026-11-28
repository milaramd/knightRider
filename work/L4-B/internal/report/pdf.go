package report

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"time"
)

// gotenberg is a minimal client for Gotenberg 8's Chromium HTML route
// (POST /forms/chromium/convert/html, multipart field "files" = index.html).
type gotenberg struct {
	base string
	hc   *http.Client
}

func newGotenberg(base string) *gotenberg {
	return &gotenberg{base: strings.TrimRight(base, "/"), hc: &http.Client{Timeout: 30 * time.Second}}
}

func (g *gotenberg) convertHTML(ctx context.Context, w io.Writer, html string) error {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("files", "index.html")
	if err != nil {
		return err
	}
	if _, err := io.WriteString(fw, html); err != nil {
		return err
	}
	// A4 portrait, small margins, print backgrounds so the traffic-light colours survive.
	for k, v := range map[string]string{
		"paperWidth": "8.27", "paperHeight": "11.7",
		"marginTop": "0.4", "marginBottom": "0.4", "marginLeft": "0.4", "marginRight": "0.4",
		"printBackground": "true", "preferCssPageSize": "false",
	} {
		_ = mw.WriteField(k, v)
	}
	if err := mw.Close(); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.base+"/forms/chromium/convert/html", &body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := g.hc.Do(req)
	if err != nil {
		return fmt.Errorf("gotenberg: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("gotenberg: %s: %s", resp.Status, b)
	}
	_, err = io.Copy(w, resp.Body)
	return err
}
