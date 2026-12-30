// Package keychain stores Controller keys only on explicit user actions.
package keychain

// #cgo LDFLAGS: -framework Foundation -framework LocalAuthentication -framework Security
// #include <stdlib.h>
// #include <Security/Security.h>
// int micaAddKey(const char *base, const char *key);
// int micaReadKey(const char *base, char *out, int limit);
// int micaDeleteKey(const char *base);
import "C"

import (
	"errors"
	"strings"
	"unsafe"
)

// Supported indicates that this build includes macOS Keychain access.
const Supported = true

// Read looks up an HTTPS Controller account or an app-specific account.
func Read(base string) (string, error) {
	account := C.CString(base)
	defer C.free(unsafe.Pointer(account))
	var data [257]C.char
	if err := check(C.micaReadKey(account, &data[0], 256)); err != nil {
		return "", err
	}
	return C.GoString(&data[0]), nil
}

// Save adds a verified key. Replacing one requires a separate Forget action.
func Save(base, key string) error {
	if !strings.HasPrefix(base, "https://") || key == "" || len(key) > 256 || strings.ContainsRune(key, 0) {
		return errors.New("Connect with the HTTPS API key first.")
	}
	account, value := C.CString(base), C.CString(key)
	defer C.free(unsafe.Pointer(account))
	defer C.free(unsafe.Pointer(value))
	return check(C.micaAddKey(account, value))
}

// Forget removes only the selected Mica account.
func Forget(base string) error {
	account := C.CString(base)
	defer C.free(unsafe.Pointer(account))
	return check(C.micaDeleteKey(account))
}

func check(status C.int) error {
	switch status {
	case C.errSecSuccess:
		return nil
	case C.errSecItemNotFound:
		return errors.New("No key saved here. Paste an API key.")
	case C.errSecDuplicateItem:
		return errors.New("Key already saved. Forget it first to replace it.")
	default:
		return errors.New("Cannot access Keychain. Unlock it or use a key manually.")
	}
}
