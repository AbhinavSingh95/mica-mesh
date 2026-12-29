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
	"strings"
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

// ReadAPIKeyFile reads a private client copy of an owner or app key.
// Never include the key or its path in a diagnostic.
func ReadAPIKeyFile(path string) (string, error) {
	data, err := readRecord(path)
	if err != nil {
		return "", errors.New("Cannot read owner.key. Check file permissions or paste the key.")
	}
	key := strings.TrimSpace(string(data))
	// rand.Text uses the unpadded base32 alphabet. Reject invitations and
	// other credentials before sending any file contents to a Controller.
	if !validSecret(key) && appName(key) == "" {
		return "", errors.New("Invalid owner.key. Paste the API key.")
	}
	return key, nil
}

func validSecret(s string) bool {
	return len(s) >= 26 && len(s) <= 256 && strings.Trim(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") == ""
}

func validName(name string) bool {
	return len(name) > 0 && len(name) <= 32 && name[0] != '-' && strings.Trim(name, "abcdefghijklmnopqrstuvwxyz0123456789-") == ""
}

const nameError = "use 1 to 32 lowercase letters, digits or hyphens. Start with a letter or digit"

// IssueAppKey stores only a verifier. The public name lets a request check
// one revocable record without scanning all of the Controller's keys.
func IssueAppKey(dir, name string) (string, error) {
	if !validName(name) {
		return "", errors.New(nameError)
	}
	if _, err := LoadOwnerKey(dir); err != nil {
		return "", err
	}
	if err := privateDir(dir); err != nil {
		return "", err
	}
	secret := "app." + name + "." + rand.Text()
	sum := sha256.Sum256([]byte(secret))
	err := publish(filepath.Join(dir, "app-"+name+".sha256"), sum[:], false)
	if errors.Is(err, os.ErrExist) {
		return "", errors.New("app key already exists. Choose another name or revoke the old key first")
	}
	if err != nil {
		return "", err
	}
	return secret, nil
}

func appName(key string) string {
	parts, ok := strings.CutPrefix(key, "app.")
	name, value, _ := strings.Cut(parts, ".")
	if !ok || !validName(name) || !validSecret(value) {
		return ""
	}
	return name
}

// AcceptsAppKey checks the current record for each request, including on
// reused HTTPS connections. Missing or unreadable records deny access.
func AcceptsAppKey(dir, secret string) bool {
	name := appName(secret)
	if name == "" {
		return false
	}
	data, err := readRecord(filepath.Join(dir, "app-"+name+".sha256"))
	return err == nil && len(data) == sha256.Size && OwnerKey(data).Accepts(secret)
}

// AppKeys lists names only. Verifiers and secrets stay private.
func AppKeys(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		name, ok := strings.CutPrefix(e.Name(), "app-")
		if !ok {
			continue
		}
		name, ok = strings.CutSuffix(name, ".sha256")
		if ok && validName(name) && e.Type().IsRegular() {
			names = append(names, name)
		}
	}
	return names, nil
}

// RevokeAppKey blocks new requests without interrupting other apps.
func RevokeAppKey(dir, name string) error {
	if !validName(name) {
		return errors.New(nameError)
	}
	err := os.Remove(filepath.Join(dir, "app-"+name+".sha256"))
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("no such key. Run mica-mesh app-key DIR to list names")
	}
	if err != nil {
		return err
	}
	return syncDirectory(dir)
}
