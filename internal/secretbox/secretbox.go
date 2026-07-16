package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"

	"github.com/Sen62455/relayctl/internal/domain"
)

const KeySize = 32

type Box struct {
	key        []byte
	keyVersion int
}

func New(key []byte, keyVersion int) (*Box, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("master key must be %d bytes", KeySize)
	}
	keyCopy := append([]byte(nil), key...)
	return &Box{key: keyCopy, keyVersion: keyVersion}, nil
}

func FromBase64(value string, keyVersion int) (*Box, error) {
	key, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return nil, fmt.Errorf("decode master key: %w", err)
	}
	return New(key, keyVersion)
}

func Random(keyVersion int) (*Box, string, error) {
	key := make([]byte, KeySize)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, "", fmt.Errorf("generate master key: %w", err)
	}
	box, err := New(key, keyVersion)
	if err != nil {
		return nil, "", err
	}
	return box, base64.StdEncoding.EncodeToString(key), nil
}

func (b *Box) Encrypt(plaintext, aad []byte) (domain.EncryptedCredential, error) {
	dataKey := make([]byte, KeySize)
	if _, err := io.ReadFull(rand.Reader, dataKey); err != nil {
		return domain.EncryptedCredential{}, fmt.Errorf("generate data key: %w", err)
	}
	dataGCM, err := newGCM(dataKey)
	if err != nil {
		return domain.EncryptedCredential{}, err
	}
	dataNonce := make([]byte, dataGCM.NonceSize())
	if _, err := io.ReadFull(rand.Reader, dataNonce); err != nil {
		return domain.EncryptedCredential{}, fmt.Errorf("generate data nonce: %w", err)
	}
	ciphertext := dataGCM.Seal(nil, dataNonce, plaintext, appendAAD(aad, "data"))

	wrapGCM, err := newGCM(b.key)
	if err != nil {
		return domain.EncryptedCredential{}, err
	}
	wrapNonce := make([]byte, wrapGCM.NonceSize())
	if _, err := io.ReadFull(rand.Reader, wrapNonce); err != nil {
		return domain.EncryptedCredential{}, fmt.Errorf("generate wrap nonce: %w", err)
	}
	wrappedKey := wrapGCM.Seal(nil, wrapNonce, dataKey, appendAAD(aad, "key"))
	return domain.EncryptedCredential{
		Ciphertext: ciphertext,
		DataNonce:  dataNonce,
		WrappedKey: wrappedKey,
		WrapNonce:  wrapNonce,
		KeyVersion: b.keyVersion,
	}, nil
}

func (b *Box) Decrypt(value domain.EncryptedCredential, aad []byte) ([]byte, error) {
	if value.KeyVersion != b.keyVersion {
		return nil, fmt.Errorf("unsupported key version %d", value.KeyVersion)
	}
	wrapGCM, err := newGCM(b.key)
	if err != nil {
		return nil, err
	}
	if len(value.WrapNonce) != wrapGCM.NonceSize() {
		return nil, errors.New("invalid wrap nonce size")
	}
	dataKey, err := wrapGCM.Open(nil, value.WrapNonce, value.WrappedKey, appendAAD(aad, "key"))
	if err != nil {
		return nil, errors.New("credential key authentication failed")
	}
	dataGCM, err := newGCM(dataKey)
	if err != nil {
		return nil, err
	}
	if len(value.DataNonce) != dataGCM.NonceSize() {
		return nil, errors.New("invalid data nonce size")
	}
	plaintext, err := dataGCM.Open(nil, value.DataNonce, value.Ciphertext, appendAAD(aad, "data"))
	if err != nil {
		return nil, errors.New("credential authentication failed")
	}
	return plaintext, nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create gcm: %w", err)
	}
	return gcm, nil
}

func appendAAD(aad []byte, purpose string) []byte {
	result := make([]byte, 0, len(aad)+len(purpose)+1)
	result = append(result, aad...)
	result = append(result, '|')
	result = append(result, purpose...)
	return result
}
