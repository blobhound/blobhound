// Package vault owns the client's private keys, age streams and ML-DSA signatures.
package vault

import (
	"bytes"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"blobhound/internal/api"
	"filippo.io/age"
)

const (
	MaxBundle          = 4096
	recoveryWorkFactor = 18
)

// Only accept a single recipient of the intended type. Delegate all age
// parsing, key unwrapping and authentication to the library.
type onlyRecipient struct {
	identity age.Identity
	kind     string
}

func (p onlyRecipient) Unwrap(stanzas []*age.Stanza) ([]byte, error) {
	if len(stanzas) != 1 || stanzas[0].Type != p.kind {
		return nil, age.ErrIncorrectIdentity
	}
	if p.kind == "scrypt" && (len(stanzas[0].Args) != 2 || stanzas[0].Args[1] != strconv.Itoa(recoveryWorkFactor)) {
		return nil, age.ErrIncorrectIdentity
	}
	return p.identity.Unwrap(stanzas)
}

type Identity struct {
	decrypt      *age.HybridIdentity
	auth, signer *mldsa.PrivateKey
}

func Generate() (*Identity, error) {
	k, err := age.GenerateHybridIdentity()
	if err != nil {
		return nil, err
	}
	auth, err := mldsa.GenerateKey(mldsa.MLDSA65())
	if err != nil {
		return nil, err
	}
	signer, err := mldsa.GenerateKey(mldsa.MLDSA65())
	if err != nil {
		return nil, err
	}
	return &Identity{k, auth, signer}, nil
}

func (i *Identity) Owner() string {
	sum := sha256.Sum256(i.auth.PublicKey().Bytes())
	return hex.EncodeToString(sum[:])
}

type keys struct {
	Version int    `json:"version"`
	Hybrid  string `json:"hybrid"`
	Auth    []byte `json:"auth"`
	Signing []byte `json:"signing"`
}

// KeyringSecret is for the OS credential store only. Use Export for backups.
func (i *Identity) KeyringSecret() ([]byte, error) {
	k := keys{1, i.decrypt.String(), i.auth.Bytes(), i.signer.Bytes()}
	defer clear(k.Auth)
	defer clear(k.Signing)
	return json.Marshal(k)
}

var errKeys = errors.New("invalid identity: hybrid age and independent ML-DSA-65 keys required")

func FromKeyring(secret []byte) (*Identity, error) {
	var k keys
	if len(secret) > MaxBundle {
		return nil, errKeys
	}
	err := json.Unmarshal(secret, &k, json.RejectUnknownMembers(true))
	defer clear(k.Auth)
	defer clear(k.Signing)
	if err != nil || k.Version != 1 || bytes.Equal(k.Auth, k.Signing) {
		return nil, errKeys
	}
	h, err := age.ParseHybridIdentity(k.Hybrid)
	if err != nil {
		return nil, errKeys
	}
	auth, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), k.Auth)
	if err != nil {
		return nil, errKeys
	}
	signer, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), k.Signing)
	if err != nil {
		return nil, errKeys
	}
	return &Identity{h, auth, signer}, nil
}

func (i *Identity) Export(passphrase []byte) ([]byte, error) {
	if len(passphrase) < 16 {
		return nil, errors.New("use a strong recovery passphrase of at least 16 bytes")
	}
	r, err := age.NewScryptRecipient(string(passphrase))
	if err != nil {
		return nil, err
	}
	r.SetWorkFactor(recoveryWorkFactor)
	secret, err := i.KeyringSecret()
	if err != nil {
		return nil, err
	}
	defer clear(secret)
	var b bytes.Buffer
	if err := encrypt(&b, bytes.NewReader(secret), r); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func Recover(bundle, passphrase []byte) (*Identity, error) {
	bad := errors.New("invalid encrypted recovery bundle or passphrase")
	if len(bundle) > MaxBundle || len(passphrase) < 16 {
		return nil, bad
	}
	k, err := age.NewScryptIdentity(string(passphrase))
	if err != nil {
		return nil, bad
	}
	k.SetMaxWorkFactor(recoveryWorkFactor)
	r, err := age.Decrypt(bytes.NewReader(bundle), onlyRecipient{k, "scrypt"})
	if err != nil {
		return nil, bad
	}
	data, err := io.ReadAll(io.LimitReader(r, MaxBundle+1))
	defer clear(data)
	if err != nil || len(data) > MaxBundle {
		return nil, bad
	}
	return FromKeyring(data)
}

func encrypt(dst io.Writer, src io.Reader, r age.Recipient) error {
	w, err := age.Encrypt(dst, r)
	if err != nil {
		return err
	}
	if _, err = io.Copy(w, src); err != nil {
		return err
	}
	return w.Close()
}

func (i *Identity) Encrypt(dst io.Writer, src io.Reader) error {
	return encrypt(dst, src, i.decrypt.Recipient())
}

func (i *Identity) Decrypt(src io.Reader) (io.Reader, error) {
	return age.Decrypt(src, onlyRecipient{i.decrypt, "mlkem768x25519"})
}

func (i *Identity) Sign(m api.Manifest) (api.Signed, error) {
	m.Version, m.Owner, m.Signer = 2, i.Owner(), i.signer.PublicKey().Bytes()
	data, err := json.Marshal(m)
	if err != nil {
		return api.Signed{}, err
	}
	sig, err := i.signer.Sign(rand.Reader, data, &mldsa.Options{Context: api.ManifestContext})
	if err != nil {
		return api.Signed{}, err
	}
	return api.Signed{Manifest: data, Signature: sig}, nil
}

// Verify against the local identity, never a public key supplied by the service.
func (i *Identity) Verify(s api.Signed) (api.Manifest, error) {
	bad := errors.New("invalid signed manifest")
	pk := i.signer.PublicKey()
	var m api.Manifest
	if len(s.Manifest) > api.MaxRecord || mldsa.Verify(pk, s.Manifest, s.Signature, &mldsa.Options{Context: api.ManifestContext}) != nil ||
		json.Unmarshal(s.Manifest, &m, json.RejectUnknownMembers(true)) != nil || m.Version != 2 || m.Owner != i.Owner() || !bytes.Equal(m.Signer, pk.Bytes()) ||
		!api.ValidID(m.ID) || m.Size < 0 || m.Size > api.MaxUpload || m.CipherSize <= m.Size || m.CipherSize-m.Size > api.MaxUploadOverhead ||
		len(m.Digest) != sha256.Size || len(m.Metadata) == 0 || len(m.Metadata) > api.MaxSealedMetadata {
		return api.Manifest{}, bad
	}
	return m, nil
}

func (i *Identity) Authenticate(req *http.Request, body []byte) error {
	var nonce [16]byte
	rand.Read(nonce[:])
	n := hex.EncodeToString(nonce[:])
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	msg := api.RequestMessage(req.URL.Scheme+"://"+req.URL.Host, req.Method, req.URL.RequestURI(), ts, n, body)
	sig, err := i.auth.Sign(rand.Reader, msg, &mldsa.Options{Context: api.RequestContext})
	if err != nil {
		return err
	}
	req.Header.Set("Blobhound-Key", base64.StdEncoding.EncodeToString(i.auth.PublicKey().Bytes()))
	req.Header.Set("Blobhound-Time", ts)
	req.Header.Set("Blobhound-Nonce", n)
	req.Header.Set("Blobhound-Signature", base64.StdEncoding.EncodeToString(sig))
	return nil
}
