package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
)

// CacheCipher authenticates the local snapshot as well as encrypting it.
// Bind the key to this identity, endpoint and cache format. Never export it.
func (i *Identity) CacheCipher(scope string) (cipher.AEAD, error) {
	secret := []byte(i.decrypt.String())
	defer clear(secret)
	key, err := hkdf.Key(sha256.New, secret, nil, "blobhound/search-cache/v1/"+scope, 32)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}
