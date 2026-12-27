package client

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"

	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"os"
	"strconv"
	"strings"

	"blobhound/internal/api"
)

var errTransfer = errors.New("storage transfer failed")
var errIntegrity = errors.New("file integrity or authentication check failed")

// Always send signed ciphertext requests to the configured API origin.
// There are no storage URLs or credentials in this protocol.
func (c *Client) transfer(ctx context.Context, method, path string, body []byte, status int) (*http.Response, error) {
	if err := c.limit.Wait(ctx); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+"/transfers/"+path, bytes.NewReader(body))
	if err != nil {
		return nil, errTransfer
	}
	if method == http.MethodPut {
		digest := sha256.Sum256(body)
		req.Header.Set("Blobhound-Chunk-SHA256", hex.EncodeToString(digest[:]))
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	if err := c.id.Authenticate(req, body); err != nil {
		return nil, err
	}
	res, err := c.objects.Do(req)
	if err != nil {
		return nil, errTransfer
	}
	if res.StatusCode != status {
		_ = res.Body.Close()
		return nil, httpError(res.StatusCode)
	}
	return res, nil
}

type temporary struct{ *os.File }

func spool() (*temporary, error) {
	f, err := os.CreateTemp("", "blobhound-*.age")
	if err != nil {
		return nil, err
	}
	return &temporary{f}, nil
}

func (f *temporary) Close() error {
	return errors.Join(f.File.Close(), os.Remove(f.Name()))
}

type cancellableReader struct {
	ctx context.Context
	src io.Reader
}

func (r cancellableReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(p)
}

// Put stages ciphertext only. The signed byte count and digest must be known
// before requesting a reservation, including for non-seekable stdin.
func (c *Client) Put(ctx context.Context, meta Metadata, src io.Reader) (Item, error) {
	return c.put(ctx, meta, VersionInfo{}, src)
}

func (c *Client) put(ctx context.Context, meta Metadata, version VersionInfo, src io.Reader) (Item, error) {
	if strings.TrimSpace(meta.Name) == "" {
		return Item{}, errors.New("name is required")
	}
	if err := meta.normalize(); err != nil {
		return Item{}, err
	}
	plain, err := json.Marshal(storedMetadata{meta, version})
	if err != nil || len(plain) > api.MaxMetadata {
		return Item{}, errors.New("metadata exceeds 16 KiB")
	}
	defer clear(plain)
	var sealed bytes.Buffer
	if err := c.id.Encrypt(&sealed, bytes.NewReader(plain)); err != nil {
		return Item{}, err
	}
	var raw [16]byte
	rand.Read(raw[:])
	m := api.Manifest{ID: hex.EncodeToString(raw[:]), Metadata: sealed.Bytes()}
	f, err := spool()
	if err != nil {
		return Item{}, err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	limited := &io.LimitedReader{R: cancellableReader{ctx, src}, N: api.MaxUpload + 1}
	if err := c.id.Encrypt(io.MultiWriter(f, h), limited); err != nil {
		return Item{}, err
	}
	if limited.N == 0 {
		return Item{}, errors.New("file exceeds the 16 MiB upload limit")
	}
	m.Size = api.MaxUpload + 1 - limited.N
	m.CipherSize, err = f.Seek(0, io.SeekCurrent)
	if err != nil || m.CipherSize <= m.Size || m.CipherSize-m.Size > api.MaxUploadOverhead {
		return Item{}, errors.New("invalid encrypted size")
	}
	m.Digest = h.Sum(nil)
	signed, err := c.id.Sign(m)
	if err != nil {
		return Item{}, err
	}
	if c.bucket != nil {
		return c.s3Put(ctx, signed, m, f)
	}
	upload := api.Upload{Signed: signed, PreviousID: version.PreviousID}
	path := "/objects/" + m.ID
	if err := c.request(ctx, http.MethodPost, path+"/reserve", upload, nil, http.StatusNoContent, 0); err != nil {
		return Item{}, err
	}
	buf := make([]byte, min(m.CipherSize, api.ChunkSize))
	for offset := int64(0); offset < m.CipherSize; offset += api.ChunkSize {
		part := buf[:min(m.CipherSize-offset, api.ChunkSize)]
		if _, err := f.ReadAt(part, offset); err != nil {
			return Item{}, err
		}
		res, err := c.transfer(ctx, http.MethodPut, m.ID+"/"+strconv.FormatInt(offset/api.ChunkSize, 10), part, http.StatusNoContent)
		if err != nil {
			return Item{}, err
		}
		if res.Body.Close() != nil {
			return Item{}, errTransfer
		}
	}
	var record api.Record
	if err := c.request(ctx, http.MethodPost, path+"/commit", upload, &record, http.StatusCreated, api.MaxRecord); err != nil {
		return Item{}, err
	}
	if !bytes.Equal(record.Manifest, signed.Manifest) || !bytes.Equal(record.Signature, signed.Signature) {
		return Item{}, errors.New("API committed an unexpected manifest")
	}
	item, _, err := c.open(record)
	return item, err
}

type download struct {
	io.Reader
	io.Closer
}

// Get returns a verified stream. A complete first pass checks the signed
// ciphertext digest, every age chunk and EOF before callers see any bytes.
// Re-reading the same private ciphertext avoids a plaintext temporary file.
func (c *Client) Get(ctx context.Context, id string) (io.ReadCloser, error) {
	if !api.ValidID(id) {
		return nil, errors.New("invalid object ID")
	}
	if c.bucket != nil {
		_, m, body, err := c.s3Read(ctx, id, false)
		if err != nil {
			return nil, err
		}
		return c.verifiedDownload(ctx, m, body)
	}
	_, m, err := c.record(ctx, id)
	if err != nil {
		return nil, err
	}
	res, err := c.transfer(ctx, http.MethodGet, m.ID, nil, http.StatusOK)
	if err != nil {
		return nil, err
	}
	return c.verifiedDownload(ctx, m, res.Body)
}

func (c *Client) verifiedDownload(ctx context.Context, m api.Manifest, body io.ReadCloser) (io.ReadCloser, error) {
	defer func() { _ = body.Close() }()
	f, err := spool()
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			_ = f.Close()
		}
	}()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(body, m.CipherSize+1))
	if err != nil || n != m.CipherSize || !bytes.Equal(h.Sum(nil), m.Digest) {
		return nil, errIntegrity
	}
	open := func() (io.Reader, error) {
		return c.id.Decrypt(cancellableReader{ctx, io.NewSectionReader(f, 0, n)})
	}
	r, err := open()
	if err != nil {
		return nil, errIntegrity
	}
	count, err := io.Copy(io.Discard, io.LimitReader(r, m.Size+1))
	if err != nil || count != m.Size {
		return nil, errIntegrity
	}
	r, err = open()
	if err != nil {
		return nil, errIntegrity
	}
	keep = true
	return &download{r, f}, nil
}
