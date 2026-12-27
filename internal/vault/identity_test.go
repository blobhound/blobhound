package vault

import (
	"bytes"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"

	"blobhound/internal/api"
	"filippo.io/age"
)

func identity(t testing.TB) *Identity {
	t.Helper()
	i, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	return i
}

func TestEncryptedRecovery(t *testing.T) {
	i := identity(t)
	p := []byte(rand.Text())
	if _, err := i.Export(nil); err == nil {
		t.Fatal("accepted empty passphrase")
	}
	b, err := i.Export(p)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(b, []byte("age-encryption.org/v1\n-> scrypt ")) || bytes.Contains(b, []byte(i.decrypt.String())) {
		t.Fatal("expected an encrypted scrypt bundle")
	}
	got, err := Recover(b, p)
	if err != nil || got.Owner() != i.Owner() || got.decrypt.String() != i.decrypt.String() || !got.signer.Equal(i.signer) {
		t.Fatal("recovery changed identity")
	}
	if _, err = Recover(b, []byte(rand.Text())); err == nil {
		t.Fatal("accepted wrong passphrase")
	}
	b[len(b)-1] ^= 1
	if _, err = Recover(b, p); err == nil {
		t.Fatal("accepted damaged bundle")
	}
}

func TestNoLegacyKeys(t *testing.T) {
	i := identity(t)
	invalid := func(k keys) {
		t.Helper()
		raw, err := json.Marshal(k)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := FromKeyring(raw); err == nil {
			t.Fatal("accepted invalid private keys")
		}
	}
	k := keys{1, i.decrypt.String(), i.auth.Bytes(), i.auth.Bytes()}
	invalid(k)
	k.Signing = i.signer.Bytes()
	k.Hybrid = "AGE-SECRET-KEY-1INVALID"
	invalid(k)
	if _, err := FromKeyring([]byte("bh1_unsupported")); err == nil {
		t.Fatal("accepted legacy identity")
	}
}

func TestHybridStream(t *testing.T) {
	i, other := identity(t), identity(t)
	source := bytes.Repeat([]byte{0, 1, 2, 255}, 70000)
	var out bytes.Buffer
	if err := i.Encrypt(&out, bytes.NewReader(source)); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(out.Bytes(), []byte("age-encryption.org/v1\n-> mlkem768x25519 ")) {
		t.Fatal("expected a hybrid age stanza")
	}
	if _, err := other.Decrypt(bytes.NewReader(out.Bytes())); err == nil {
		t.Fatal("decrypted with another identity")
	}
	r, err := age.Decrypt(bytes.NewReader(out.Bytes()), i.decrypt)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(r)
	if err != nil || !bytes.Equal(got, source) {
		t.Fatal("age compatibility")
	}
	data := out.Bytes()
	data[len(data)-1] ^= 1
	r, err = i.Decrypt(bytes.NewReader(data))
	if err == nil {
		_, err = io.Copy(io.Discard, r)
	}
	if err == nil {
		t.Fatal("authenticated a corrupted final chunk")
	}
}

func TestManifestProvenance(t *testing.T) {
	i, other := identity(t), identity(t)
	if _, err := i.Sign(api.Manifest{ID: "\xff"}); err == nil {
		t.Fatal("signed invalid UTF-8")
	}
	m := api.Manifest{ID: strings.Repeat("a", 32), Size: 1, CipherSize: 1800, Digest: make([]byte, sha256.Size), Metadata: []byte("opaque")}
	s, err := i.Sign(m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = i.Verify(s); err != nil {
		t.Fatal(err)
	}
	if _, err = other.Verify(s); err == nil {
		t.Fatal("trusted a foreign signing key")
	}
	if mldsa.Verify(i.auth.PublicKey(), s.Manifest, s.Signature, &mldsa.Options{Context: api.ManifestContext}) == nil {
		t.Fatal("request key reused")
	}
	if mldsa.Verify(i.signer.PublicKey(), s.Manifest, s.Signature, &mldsa.Options{Context: api.RequestContext}) == nil {
		t.Fatal("signature context reused")
	}
	s.Manifest[0] ^= 1
	if _, err = i.Verify(s); err == nil {
		t.Fatal("accepted edited manifest")
	}
}

func FuzzIdentity(f *testing.F) {
	secret, err := identity(f).KeyringSecret()
	if err != nil {
		f.Fatal(err)
	}
	f.Add(secret)
	f.Add([]byte("{}"))
	f.Fuzz(func(t *testing.T, b []byte) {
		i, err := FromKeyring(b)
		if err != nil {
			return
		}
		buf, err := i.KeyringSecret()
		if err != nil {
			t.Fatal(err)
		}
		restored, err := FromKeyring(buf)
		if err != nil || i.Owner() != restored.Owner() {
			t.Fatal("identity did not round trip")
		}
	})
}

func BenchmarkEncrypt(b *testing.B) {
	i := identity(b)
	data := make([]byte, 1<<20)
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		if err := i.Encrypt(io.Discard, bytes.NewReader(data)); err != nil {
			b.Fatal(err)
		}
	}
}

func TestKeyringFormat(t *testing.T) {
	i := identity(t)
	secret, err := i.KeyringSecret()
	if err != nil {
		t.Fatal(err)
	}
	defer clear(secret)
	for _, prefix := range []string{`{"extra":1,`, `{"version":1,`} {
		if _, err := FromKeyring(append([]byte(prefix), secret[1:]...)); err != errKeys {
			t.Error("accepted ambiguous keyring data")
		}
	}
	if _, err := FromKeyring(make([]byte, MaxBundle+1)); err != errKeys {
		t.Error("accepted oversized keyring data")
	}
	for name, edit := range map[string]func(*keys){
		"version":            func(k *keys) { k.Version++ },
		"short auth seed":    func(k *keys) { k.Auth = k.Auth[1:] },
		"short signing seed": func(k *keys) { k.Signing = k.Signing[1:] },
	} {
		t.Run(name, func(t *testing.T) {
			k := keys{1, i.decrypt.String(), i.auth.Bytes(), i.signer.Bytes()}
			edit(&k)
			raw, err := json.Marshal(k)
			if err != nil {
				t.Fatal(err)
			}
			if id, err := FromKeyring(raw); err != errKeys || id != nil {
				t.Fatal("accepted invalid identity or exposed a parser error")
			}
		})
	}
}

func TestRecipientPolicy(t *testing.T) {
	i, other := identity(t), identity(t)
	var b bytes.Buffer
	w, err := age.Encrypt(&b, i.decrypt.Recipient(), other.decrypt.Recipient())
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := i.Decrypt(&b); err == nil {
		t.Fatal("accepted a file addressed to multiple recipients")
	}

	p := []byte(rand.Text())
	r, err := age.NewScryptRecipient(string(p))
	if err != nil {
		t.Fatal(err)
	}
	r.SetWorkFactor(10)
	secret, err := i.KeyringSecret()
	if err != nil {
		t.Fatal(err)
	}
	defer clear(secret)
	b.Reset()
	if err := encrypt(&b, bytes.NewReader(secret), r); err != nil {
		t.Fatal(err)
	}
	if _, err := i.Decrypt(bytes.NewReader(b.Bytes())); err == nil {
		t.Fatal("accepted a recovery bundle as a file")
	}
	for _, tc := range []struct{ bundle, password []byte }{
		{b.Bytes(), p}, {b.Bytes(), p[:15]}, {make([]byte, MaxBundle+1), p},
	} {
		if got, err := Recover(tc.bundle, tc.password); err == nil || got != nil {
			t.Fatal("accepted weak or oversized recovery input")
		}
	}
}

func TestEncryptIOErrors(t *testing.T) {
	i := identity(t)
	if err := i.Encrypt(io.Discard, iotest.ErrReader(io.ErrUnexpectedEOF)); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("lost source error: %v", err)
	}
	r, w := io.Pipe()
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if err := i.Encrypt(w, strings.NewReader("data")); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("lost destination error: %v", err)
	}
}

func TestAuthenticate(t *testing.T) {
	i := identity(t)
	req, err := http.NewRequestWithContext(t.Context(), "POST", "https://api.example:8443/v2/a%2Fb?x=1&x=2", nil)
	if err != nil {
		t.Fatal(err)
	}
	body := []byte("request data")
	var previous string
	for range 2 {
		if err := i.Authenticate(req, body); err != nil {
			t.Fatal(err)
		}
		h := req.Header
		n := h.Get("Blobhound-Nonce")
		if !api.ValidID(n) || n == previous {
			t.Fatal("invalid or repeated nonce")
		}
		previous = n
		key := i.auth.PublicKey()
		if h.Get("Blobhound-Key") != base64.StdEncoding.EncodeToString(key.Bytes()) {
			t.Fatal("unexpected request public key")
		}
		sig, err := base64.StdEncoding.DecodeString(h.Get("Blobhound-Signature"))
		if err != nil {
			t.Fatal(err)
		}
		msg := api.RequestMessage("https://api.example:8443", "POST", "/v2/a%2Fb?x=1&x=2", h.Get("Blobhound-Time"), n, body)
		opts := &mldsa.Options{Context: api.RequestContext}
		if mldsa.Verify(key, msg, sig, opts) != nil ||
			mldsa.Verify(i.signer.PublicKey(), msg, sig, opts) == nil ||
			mldsa.Verify(key, msg, sig, &mldsa.Options{Context: api.ManifestContext}) == nil {
			t.Fatal("request signature, key or context mismatch")
		}
	}
}

// A valid signature alone is insufficient. Validate the signed fields as well.
func TestSignedManifestValidation(t *testing.T) {
	i := identity(t)
	valid := api.Manifest{
		Version: 2, Owner: i.Owner(), Signer: i.signer.PublicKey().Bytes(), ID: strings.Repeat("f", 32),
		Size: api.MaxUpload, CipherSize: api.MaxUpload + api.MaxUploadOverhead, Digest: make([]byte, sha256.Size), Metadata: make([]byte, api.MaxSealedMetadata),
	}
	s, err := i.Sign(valid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := i.Verify(s); err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*api.Manifest){
		"version":              func(m *api.Manifest) { m.Version-- },
		"owner":                func(m *api.Manifest) { m.Owner = "" },
		"signer":               func(m *api.Manifest) { m.Signer = i.auth.PublicKey().Bytes() },
		"id":                   func(m *api.Manifest) { m.ID = strings.ToUpper(m.ID) },
		"negative size":        func(m *api.Manifest) { m.Size = -1 },
		"oversized":            func(m *api.Manifest) { m.Size++ },
		"short ciphertext":     func(m *api.Manifest) { m.CipherSize = m.Size },
		"oversized ciphertext": func(m *api.Manifest) { m.CipherSize++ },
		"digest":               func(m *api.Manifest) { m.Digest = m.Digest[1:] },
		"empty metadata":       func(m *api.Manifest) { m.Metadata = nil },
		"oversized metadata":   func(m *api.Manifest) { m.Metadata = append(m.Metadata, 0) },
	} {
		t.Run(name, func(t *testing.T) {
			m := valid
			edit(&m)
			data, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			sig, err := i.signer.Sign(rand.Reader, data, &mldsa.Options{Context: api.ManifestContext})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := i.Verify(api.Signed{Manifest: data, Signature: sig}); err == nil {
				t.Fatal("accepted invalid signed manifest")
			}
		})
	}
}

func TestPrivateCacheScope(t *testing.T) {
	i := identity(t)
	a, err := i.CacheCipher("a")
	if err != nil {
		t.Fatal(err)
	}
	plain := []byte("private search metadata")
	encrypt := func() []byte {
		return a.Seal(nil, nil, plain, nil) // #nosec G407 -- NewGCMWithRandomNonce generates and prepends its own nonce
	}
	encrypted := encrypt()
	if bytes.Equal(encrypted, encrypt()) || bytes.Contains(encrypted, plain) {
		t.Fatal("cache did not use randomized encryption")
	}
	for _, tc := range []struct {
		id    *Identity
		scope string
		valid bool
	}{{i, "a", true}, {i, "b", false}, {identity(t), "a", false}} {
		aead, err := tc.id.CacheCipher(tc.scope)
		if err != nil {
			t.Fatal(err)
		}
		got, err := aead.Open(nil, nil, encrypted, nil)
		if (err == nil) != tc.valid || tc.valid && !bytes.Equal(got, plain) {
			t.Fatal("cache identity or scope mismatch")
		}
	}
}
