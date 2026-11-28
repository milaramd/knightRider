package report

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ErrNoPDFBackend: neither Gotenberg nor a local Chrome is available. The
// caller should offer the HTML page (its print CSS yields the same A4 layout).
var ErrNoPDFBackend = errors.New("no PDF backend: set RODI_GOTENBERG_URL or install chromium (RODI_CHROME)")

// DefaultConverter picks Gotenberg when a URL is configured, with local
// headless Chrome as automatic fallback when Gotenberg is down.
func DefaultConverter(gotenbergURL string) PDFConverter {
	var cs chain
	if gotenbergURL != "" {
		cs = append(cs, Gotenberg{URL: gotenbergURL})
	}
	if bin := FindChrome(); bin != "" {
		cs = append(cs, Chrome{Bin: bin})
	}
	if len(cs) == 0 {
		return nil
	}
	return cs
}

type chain []PDFConverter

func (c chain) Convert(ctx context.Context, html []byte) ([]byte, error) {
	var errs []error
	for _, conv := range c {
		b, err := conv.Convert(ctx, html)
		if err == nil {
			return b, nil
		}
		errs = append(errs, err)
	}
	return nil, errors.Join(errs...)
}

// Gotenberg 8: POST /forms/chromium/convert/html with index.html.
// The template sets @page A4 / margin 0, so preferCssPageSize keeps it exact.
type Gotenberg struct {
	URL    string
	Client *http.Client
}

func (g Gotenberg) Convert(ctx context.Context, html []byte) ([]byte, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("files", "index.html")
	if err != nil {
		return nil, err
	}
	if _, err := fw.Write(html); err != nil {
		return nil, err
	}
	for k, v := range map[string]string{
		"preferCssPageSize": "true", "printBackground": "true",
		"marginTop": "0", "marginBottom": "0", "marginLeft": "0", "marginRight": "0",
	} {
		_ = mw.WriteField(k, v)
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	url := strings.TrimRight(g.URL, "/") + "/forms/chromium/convert/html"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, &body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	cl := g.Client
	if cl == nil {
		cl = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := cl.Do(req)
	if err != nil {
		return nil, fmt.Errorf("gotenberg: %w", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 50<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("gotenberg: %s: %.200s", resp.Status, b)
	}
	return b, nil
}

// Chrome renders with a local headless Chrome/Chromium (same engine as Gotenberg).
type Chrome struct{ Bin string }

// FindChrome returns RODI_CHROME or the first chrome-like binary on PATH.
func FindChrome() string {
	if b := os.Getenv("RODI_CHROME"); b != "" {
		return b
	}
	for _, n := range []string{"chromium", "chromium-browser", "google-chrome-stable", "google-chrome", "chrome"} {
		if p, err := exec.LookPath(n); err == nil {
			return p
		}
	}
	return ""
}

func (c Chrome) Convert(ctx context.Context, html []byte) ([]byte, error) {
	dir, err := os.MkdirTemp("", "rodi-pdf-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	in, out := filepath.Join(dir, "index.html"), filepath.Join(dir, "out.pdf")
	if err := os.WriteFile(in, html, 0o600); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.Bin, "--headless=new", "--disable-gpu", "--no-sandbox",
		"--no-first-run", "--disable-extensions", "--user-data-dir="+filepath.Join(dir, "profile"),
		"--no-pdf-header-footer", "--print-to-pdf="+out, "file://"+in)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("chrome: %w: %.300s", err, stderr.String())
	}
	b, err := os.ReadFile(out)
	if err != nil {
		return nil, fmt.Errorf("chrome produced no pdf: %w: %.300s", err, stderr.String())
	}
	return b, nil
}

// PDFAvailable reports whether NewRenderer(gotenbergURL).PDF has a backend
// (Gotenberg configured or a local Chrome/Chromium found). The public payload
// only advertises a pdf_url when this is true.
func PDFAvailable(gotenbergURL string) bool { return DefaultConverter(gotenbergURL) != nil }
