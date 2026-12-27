package client

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json/v2"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"blobhound/internal/api"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/signer/v4"
)

type S3Config struct {
	Endpoint, Bucket, Region, Style    string
	AccessKey, SecretKey, SessionToken string
}

type s3Bucket struct {
	root, prefix, region string
	credentials          aws.Credentials
	http                 *http.Client
}

func (c *Client) UsingS3() bool { return c.bucket != nil }

var bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
var errS3 = errors.New("S3 request failed, check endpoint, region and bucket permissions")

func newS3(cfg Config, owner string) (*s3Bucket, error) {
	s := cfg.S3
	if s == nil || cfg.Storage == "hosted" || !bucketName.MatchString(s.Bucket) || strings.Contains(s.Bucket, "..") ||
		s.Region == "" || s.AccessKey == "" || s.SecretKey == "" {
		return nil, errors.New("S3 requires BLOBHOUND_S3_ENDPOINT, BLOBHOUND_S3_BUCKET, AWS_REGION, AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY")
	}
	u, err := endpoint(s.Endpoint, cfg.AllowLoopbackHTTP)
	if err != nil || u.Path != "" {
		return nil, errors.New("BLOBHOUND_S3_ENDPOINT must be an HTTPS origin without a bucket path")
	}
	switch s.Style {
	case "", "path":
		u.Path = "/" + s.Bucket
	case "virtual":
		if u.Scheme != "https" {
			return nil, errors.New("virtual-hosted S3 requires HTTPS")
		}
		u.Host = s.Bucket + "." + u.Host
	default:
		return nil, errors.New("BLOBHOUND_S3_STYLE must be path or virtual")
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DisableCompression = true
	tr.MaxResponseHeaderBytes = 64 << 10
	return &s3Bucket{
		root: u.String(), prefix: "blobhound/v2/" + owner + "/", region: s.Region,
		credentials: aws.Credentials{AccessKeyID: s.AccessKey, SecretAccessKey: s.SecretKey, SessionToken: s.SessionToken},
		http:        &http.Client{Transport: tr, Timeout: 5 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}, nil
}

// Only SigV4 credentials go to the selected bucket. Never sign a redirect or
// use a returned key as a URL. Never include provider error bodies in errors.
func (b *s3Bucket) do(req *http.Request, digest []byte, want int) (io.ReadCloser, error) {
	if digest == nil {
		sum := sha256.Sum256(nil)
		digest = sum[:]
	}
	hexSum := hex.EncodeToString(digest)
	req.Header.Set("X-Amz-Content-Sha256", hexSum)
	if err := v4.NewSigner().SignHTTP(req.Context(), b.credentials, req, hexSum, "s3", b.region, time.Now().UTC()); err != nil {
		return nil, errS3
	}
	res, err := b.http.Do(req)
	if err != nil {
		return nil, errS3
	}
	if res.StatusCode != want && (want != http.StatusPartialContent || res.StatusCode != http.StatusOK) {
		_ = res.Body.Close()
		return nil, fmt.Errorf("S3 HTTP %d, check bucket configuration and permissions", res.StatusCode)
	}
	return res.Body, nil
}

func (b *s3Bucket) object(id string) string { return b.root + "/" + b.prefix + id }

// One immutable object makes publication, expiry and deletion atomic. A
// length-prefixed signed record lets list/search use a bounded range GET.
func (c *Client) s3Put(ctx context.Context, s api.Signed, m api.Manifest, f *temporary) (Item, error) {
	record := api.Record{Signed: s, CreatedAt: time.Now().UTC()}
	data, err := json.Marshal(record)
	if err != nil || len(data) > api.MaxRecord {
		return Item{}, errors.New("oversized S3 record")
	}
	prefix := binary.BigEndian.AppendUint32(nil, uint32(len(data))) // #nosec G115 -- bounded by MaxRecord
	prefix = append(prefix, data...)
	stream := func() io.Reader {
		return io.MultiReader(bytes.NewReader(prefix), io.NewSectionReader(f, 0, m.CipherSize))
	}
	h := sha256.New()
	if _, err := io.Copy(h, stream()); err != nil {
		return Item{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.bucket.object(m.ID), stream())
	if err != nil {
		return Item{}, errS3
	}
	req.ContentLength = int64(len(prefix)) + m.CipherSize
	req.Header.Set("If-None-Match", "*")
	req.Header.Set("Content-Type", "application/octet-stream")
	body, err := c.bucket.do(req, h.Sum(nil), http.StatusOK)
	if err != nil {
		return Item{}, err
	}
	_ = body.Close()
	item, _, err := c.open(record)
	return item, err
}

func (c *Client) s3Read(ctx context.Context, id string, metadataOnly bool) (Item, api.Manifest, io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.bucket.object(id), nil)
	if err != nil {
		return Item{}, api.Manifest{}, nil, errS3
	}
	status := http.StatusOK
	if metadataOnly {
		req.Header.Set("Range", fmt.Sprintf("bytes=0-%d", api.MaxRecord+3))
		status = http.StatusPartialContent
	}
	body, err := c.bucket.do(req, nil, status)
	if err != nil {
		return Item{}, api.Manifest{}, nil, err
	}
	var size uint32
	var record api.Record
	if binary.Read(body, binary.BigEndian, &size) != nil || size > api.MaxRecord {
		_ = body.Close()
		return Item{}, api.Manifest{}, nil, errIntegrity
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(body, data); err != nil || json.Unmarshal(data, &record, json.RejectUnknownMembers(true)) != nil {
		_ = body.Close()
		return Item{}, api.Manifest{}, nil, errIntegrity
	}
	item, m, err := c.open(record)
	if err != nil || m.ID != id {
		_ = body.Close()
		return Item{}, api.Manifest{}, nil, errIntegrity
	}
	if metadataOnly {
		_ = body.Close()
		body = nil
	}
	return item, m, body, nil
}

func (b *s3Bucket) delete(ctx context.Context, id string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, b.object(id), nil)
	if err != nil {
		return errS3
	}
	body, err := b.do(req, nil, http.StatusNoContent)
	if err != nil {
		return err
	}
	return body.Close()
}

func (c *Client) s3List(ctx context.Context, limit int, after string, cached map[string]Item) (Results, error) {
	b := c.bucket
	q := url.Values{"list-type": {"2"}, "prefix": {b.prefix}, "max-keys": {strconv.Itoa(limit)}}
	if after != "" {
		q.Set("start-after", b.prefix+after)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.root+"?"+q.Encode(), nil)
	if err != nil {
		return Results{}, errS3
	}
	body, err := b.do(req, nil, http.StatusOK)
	if err != nil {
		return Results{}, err
	}
	defer func() { _ = body.Close() }()
	var page struct {
		XMLName     xml.Name `xml:"ListBucketResult"`
		IsTruncated *bool
		Contents    []struct{ Key string }
	}
	const maxList = 1 << 20
	data, err := io.ReadAll(io.LimitReader(body, maxList+1))
	if err != nil || len(data) > maxList || xml.Unmarshal(data, &page) != nil || page.IsTruncated == nil || len(page.Contents) > limit || *page.IsTruncated && len(page.Contents) == 0 {
		return Results{}, errS3
	}
	out := Results{Items: make([]Item, 0, len(page.Contents))}
	for _, entry := range page.Contents {
		id, ok := strings.CutPrefix(entry.Key, b.prefix)
		if !ok || !api.ValidID(id) || id <= after {
			return Results{}, errS3
		}
		item, ok := cached[id]
		if !ok {
			item, err = c.Inspect(ctx, id)
			if err != nil {
				return Results{}, err
			}
		}
		out.Items = append(out.Items, item)
		after = id
	}
	if *page.IsTruncated {
		out.Next = after
	}
	return out, nil
}

// Bucket keys are random version IDs, so pagination must follow grouping.
func (c *Client) s3Current(ctx context.Context, limit int, after string) (Results, error) {
	index, err := c.searchIndex(ctx)
	if err != nil {
		return Results{}, err
	}
	items := currentVersions(index)
	items = slices.DeleteFunc(items, func(item Item) bool { return item.ID <= after })
	slices.SortFunc(items, func(a, b Item) int { return strings.Compare(a.ID, b.ID) })
	out := Results{Items: items}
	if len(items) > limit {
		out.Items = items[:limit]
		out.Next = items[limit-1].ID
	}
	return out, nil
}
