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

// Gotenberg converts HTML to PDF via Gotenberg 8's Chromium route
// (POST /forms/chromium/convert/html, multipart field "files" = index.html).
// Started with `docker compose --profile pdf up gotenberg` (port 3000).
type Gotenberg struct {
	URL  string
	HTTP *http.Client
}

func NewGotenberg(url string) *Gotenberg {
	return &Gotenberg{URL: strings.TrimRight(url, "/"), HTTP: &http.Client{Timeout: 60 * time.Second}}
}

func (g *Gotenberg) HTMLToPDF(ctx context.Context, w io.Writer, html string) error {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("files", "index.html")
	if err != nil {
		return err
	}
	if _, err := io.WriteString(fw, html); err != nil {
		return err
	}
	_ = mw.WriteField("paperWidth", "8.27") // A4
	_ = mw.WriteField("paperHeight", "11.7")
	_ = mw.WriteField("printBackground", "true")
	if err := mw.Close(); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.URL+"/forms/chromium/convert/html", &body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := g.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("gotenberg: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("gotenberg: %s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	_, err = io.Copy(w, resp.Body)
	return err
}
