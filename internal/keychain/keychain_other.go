//go:build !darwin || !cgo

package keychain

import "errors"

const Supported = false

var unavailable = errors.New("Keychain needs a native macOS build.")

func Read(string) (string, error) { return "", unavailable }
func Save(string, string) error   { return unavailable }
func Forget(string) error         { return unavailable }
