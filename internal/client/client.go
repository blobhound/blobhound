// Package client implements the CLI's signed storage API and gateway transfers.
package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"blobhound/internal/api"
	"blobhound/internal/embedding"
	"blobhound/internal/vault"
	"golang.org/x/time/rate"
)

type Item struct {
	Metadata
	VersionInfo
	ID         string    `json:"id"`
	Encryption string    `json:"encryption"`
	Size       int64     `json:"size"`
	CreatedAt  time.Time `json:"created_at"`
	Score      *float64  `json:"score,omitempty"`
}

type Results struct {
	Items []Item `json:"items"`
	Next  string `json:"next,omitempty"`
}

type Config struct {
	Storage           string
	S3                *S3Config
	API               string
	AllowLoopbackHTTP bool
	Embeddings        embedding.Backend
	CacheDir          string
}

type Client struct {
	bucket   *s3Bucket
	base     string
	id       *vault.Identity
	http     *http.Client
	objects  *http.Client
	model    embedding.Backend
	cacheDir string
	limit    *rate.Limiter
}

func endpoint(raw string, local bool) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.ForceQuery || u.RawQuery != "" || strings.ContainsAny(raw, "#%") ||
		u.Scheme != "https" && (!local || u.Scheme != "http" || !net.ParseIP(u.Hostname()).IsLoopback()) {
		return nil, errors.New("expected an HTTPS base URL without credentials, query or fragment")
	}
	u.Path = strings.TrimSuffix(u.Path, "/")
	return u, nil
}

func New(cfg Config, id *vault.Identity) (*Client, error) {
	if id == nil {
		return nil, errors.New("missing identity")
	}
	if cfg.Embeddings == nil {
		cfg.Embeddings = embedding.Potion{}
	}
	if cfg.Storage != "hosted" && cfg.Storage != "" && cfg.Storage != "s3" {
		return nil, errors.New("BLOBHOUND_STORAGE must be hosted or s3")
	}
	if cfg.Storage == "s3" || cfg.S3 != nil {
		bucket, err := newS3(cfg, id.Owner())
		if err != nil {
			return nil, err
		}
		return &Client{bucket: bucket, id: id, model: cfg.Embeddings, cacheDir: cfg.CacheDir, base: bucket.root}, nil
	}
	base, err := endpoint(cfg.API, cfg.AllowLoopbackHTTP)
	if err != nil {
		return nil, fmt.Errorf("BLOBHOUND_URL: %w", err)
	}
	if base.Path != "" {
		return nil, errors.New("BLOBHOUND_URL: use the API origin without a path or /v2")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{
		MinVersion:       tls.VersionTLS13,
		CurvePreferences: []tls.CurveID{tls.X25519MLKEM768, tls.SecP256r1MLKEM768, tls.SecP384r1MLKEM1024},
	}
	transport.DisableCompression = true
	transport.MaxResponseHeaderBytes = 64 << 10
	transport.ResponseHeaderTimeout = 2 * time.Minute
	objects := transport.Clone()
	objects.DialTLSContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return dialStorageTLS(ctx, network, addr, objects.TLSClientConfig)
	}
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{
		base: base.String() + "/v2", id: id, model: cfg.Embeddings, cacheDir: cfg.CacheDir,
		http:    &http.Client{Transport: transport, Timeout: 2 * time.Minute, CheckRedirect: noRedirect},
		objects: &http.Client{Transport: objects, Timeout: time.Hour, CheckRedirect: noRedirect},
		limit:   rate.NewLimiter(15, 15), // Match hosted identity pacing for long syncs.
	}, nil
}

// The same storage endpoint can intermittently reject a hybrid ClientHello.
// Retry only a peer alert during the handshake, before HTTP sees a connection.
// Keep the same TLS requirements and one deadline across all attempts.
func dialStorageTLS(ctx context.Context, network, addr string, cfg *tls.Config) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	dialer := tls.Dialer{Config: cfg}
	for attempt := 1; ; attempt++ {
		conn, err := dialer.DialContext(ctx, network, addr)
		var op *net.OpError
		if err == nil || attempt >= 10 || !errors.As(err, &op) || op.Op != "remote error" {
			return conn, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(min(attempt, 5)) * 100 * time.Millisecond):
		}
	}
}

type httpError int

func (e httpError) Error() string {
	switch e {
	case http.StatusPreconditionRequired:
		return "hosted storage requires a verified email. Run blobhound verify in your own terminal"
	case http.StatusRequestEntityTooLarge:
		return "blobhound API: HTTP 413, upload or request too large (16 MiB per file)"
	case http.StatusTooManyRequests:
		return "blobhound API: HTTP 429. Try again later"
	}
	return fmt.Sprintf("blobhound API: HTTP %d", int(e))
}

func (c *Client) request(ctx context.Context, method, path string, in, out any, status, limit int) error {
	if err := c.limit.Wait(ctx); err != nil {
		return err
	}
	var body []byte
	var err error
	if in != nil {
		body, err = json.Marshal(in)
		if err != nil {
			return err
		}
		if len(body) > api.MaxRecord {
			return errors.New("oversized request")
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid API request")
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if err := c.id.Authenticate(req, body); err != nil {
		return err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return errors.New("API request failed, check connectivity and hybrid TLS 1.3 support")
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != status {
		return httpError(res.StatusCode)
	}
	if out == nil {
		return nil
	}
	if res.ContentLength > int64(limit) {
		return errors.New("oversized API response")
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, int64(limit)+1))
	if err != nil || len(b) > limit || json.Unmarshal(b, out, json.RejectUnknownMembers(true)) != nil {
		return errors.New("invalid or oversized API response")
	}
	return nil
}

func (c *Client) open(record api.Record) (Item, api.Manifest, error) {
	m, err := c.id.Verify(record.Signed)
	if err != nil {
		return Item{}, api.Manifest{}, err
	}
	bad := errors.New("invalid encrypted record")
	r, err := c.id.Decrypt(bytes.NewReader(m.Metadata))
	if err != nil {
		return Item{}, api.Manifest{}, bad
	}
	data, err := io.ReadAll(io.LimitReader(r, api.MaxMetadata+1))
	defer clear(data)
	var meta storedMetadata
	if err != nil || len(data) > api.MaxMetadata || json.Unmarshal(data, &meta) != nil ||
		strings.TrimSpace(meta.Name) == "" || meta.normalize() != nil || !meta.normalizeVersion(m.ID) || record.CreatedAt.IsZero() {
		return Item{}, api.Manifest{}, bad
	}
	return Item{ID: m.ID, Size: m.Size, CreatedAt: record.CreatedAt, Encryption: "age-mlkem768x25519",
		Metadata: meta.Metadata, VersionInfo: meta.VersionInfo}, m, nil
}

func (c *Client) record(ctx context.Context, id string) (Item, api.Manifest, error) {
	if !api.ValidID(id) {
		return Item{}, api.Manifest{}, errors.New("invalid object ID")
	}
	if c.bucket != nil {
		item, m, _, err := c.s3Read(ctx, id, true)
		return item, m, err
	}
	var r api.Record
	if err := c.request(ctx, http.MethodGet, "/objects/"+id, nil, &r, http.StatusOK, api.MaxRecord); err != nil {
		return Item{}, api.Manifest{}, err
	}
	item, m, err := c.open(r)
	if err != nil {
		return Item{}, api.Manifest{}, err
	}
	if m.ID != id {
		return Item{}, api.Manifest{}, errors.New("unexpected object ID")
	}
	return item, m, nil
}

func (c *Client) Inspect(ctx context.Context, id string) (Item, error) {
	item, _, err := c.record(ctx, id)
	return item, err
}

func (c *Client) Delete(ctx context.Context, id string) error {
	if !api.ValidID(id) {
		return errors.New("invalid object ID")
	}
	if c.bucket != nil {
		return c.bucket.delete(ctx, id)
	}
	return c.request(ctx, http.MethodDelete, "/objects/"+id, nil, nil, http.StatusNoContent, 0)
}

func (c *Client) List(ctx context.Context, limit int, after string) (Results, error) {
	if after != "" && !api.ValidID(after) {
		return Results{}, errors.New("invalid list cursor")
	}
	if limit == 0 {
		limit = 50
	}
	if limit < 1 || limit > api.MaxResults {
		return Results{}, fmt.Errorf("limit must be 1 to %d", api.MaxResults)
	}
	if c.bucket != nil {
		return c.s3Current(ctx, limit, after)
	}
	path := fmt.Sprintf("/objects?limit=%d&after=%s", limit, after)
	var records api.Results
	if err := c.request(ctx, http.MethodGet, path, nil, &records, http.StatusOK, limit*api.MaxRecord+1024); err != nil {
		return Results{}, err
	}
	if records.Items == nil || len(records.Items) > limit {
		return Results{}, errors.New("invalid object page")
	}
	out := Results{Items: make([]Item, 0, len(records.Items)), Next: records.Next}
	for _, r := range records.Items {
		item, _, err := c.open(r)
		if err != nil {
			return Results{}, err
		}
		if item.ID <= after {
			return Results{}, errors.New("invalid record order")
		}
		out.Items = append(out.Items, item)
		after = item.ID
	}
	if out.Next != "" && (len(out.Items) == 0 || out.Next != after) {
		return Results{}, errors.New("invalid page cursor from API")
	}
	return out, nil
}
