// Package remote manages credentials for an owner's remote mesh.
package remote

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// OwnerKey holds only the SHA-256 verifier of a randomly generated bearer key.
type OwnerKey [sha256.Size]byte

func (k OwnerKey) Accepts(secret string) bool {
	sum := sha256.Sum256([]byte(secret))
	return subtle.ConstantTimeCompare(k[:], sum[:]) == 1
}

// IssueOwnerKey publishes one verifier. The caller shows the owner the new secret once.
func IssueOwnerKey(dir string, rotate bool) (string, error) {
	if err := privateDir(dir); err != nil {
		return "", err
	}
	secret := rand.Text()
	sum := sha256.Sum256([]byte(secret))
	err := publish(filepath.Join(dir, "owner.sha256"), sum[:], rotate)
	if errors.Is(err, os.ErrExist) {
		return "", errors.New("owner key already exists. Use owner-key --rotate to replace it")
	}
	if err != nil {
		return "", err
	}
	return secret, nil
}

func LoadOwnerKey(dir string) (OwnerKey, error) {
	var key OwnerKey
	data, err := readRecord(filepath.Join(dir, "owner.sha256"))
	if err != nil {
		return key, fmt.Errorf("read owner key verifier: %w. Check DIR or run mica-mesh owner-key DIR", err)
	}
	if len(data) != len(key) {
		return key, errors.New("invalid owner key verifier. Use owner-key --rotate")
	}
	copy(key[:], data)
	return key, nil
}
