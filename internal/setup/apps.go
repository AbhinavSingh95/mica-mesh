package setup

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/AbhinavSingh95/mica-mesh/internal/connect"
	"golang.org/x/sys/unix"
)

// Open each private directory relative to its parent without following links.
// Only SaveAppProfile may create them.
func (l Layout) appDirectory(app string, create bool) (*os.File, error) {
	if (connect.Profile{App: app}).Filename() == "" {
		return nil, errors.New("Unsupported app profile.")
	}
	root, err := l.ManagedDataRoot()
	if err != nil {
		return nil, err
	}
	dir, err := openDataRoot(root, create)
	if err != nil {
		return nil, err
	}
	for _, name := range []string{"Apps", app} {
		next, err := managedDirectory(dir, name, create)
		if err == nil {
			err = privateDirectory(next)
		}
		if err = errors.Join(err, dir.Close()); err != nil {
			if next != nil {
				err = errors.Join(err, next.Close())
			}
			return nil, err
		}
		dir = next
	}
	return dir, nil
}

// AppProfile reads a native profile without inspecting the client's other files.
// Absence is reported as os.ErrNotExist.
func (l Layout) AppProfile(app string) (_ connect.Profile, err error) {
	dir, err := l.appDirectory(app, false)
	if err != nil {
		return connect.Profile{}, err
	}
	defer func() { err = errors.Join(err, dir.Close()) }()
	return readAppProfile(dir, app)
}

func readAppProfile(dir *os.File, app string) (connect.Profile, error) {
	data, err := readAppFile(dir, (connect.Profile{App: app}).Filename())
	if err != nil {
		return connect.Profile{}, err
	}
	p, err := connect.ParseProfile(app, data)
	if err != nil {
		return connect.Profile{}, err
	}
	if p.App == "codex" {
		catalog, err := readAppFile(dir, connect.CodexCatalog)
		if err != nil || catalog != p.Catalog() {
			return connect.Profile{}, errors.New("Codex catalog missing or changed. Check models.json.")
		}
	}
	return p, nil
}

func readAppFile(dir *os.File, name string) (string, error) {
	file, err := openRegular(int(dir.Fd()), name)
	if err != nil {
		return "", err
	}
	// The URL is bounded to 2048 bytes and the model ID to 256. Both may
	// appear more than once. Reject unrelated or extended files.
	const limit = 8 << 10
	if name == "keys.json" {
		if info, err := file.Stat(); err != nil || info.Mode().Perm()&0077 != 0 {
			return "", errors.Join(errors.New("LLM keys must be private"), file.Close())
		}
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err = errors.Join(err, file.Close()); err != nil {
		return "", err
	}
	if len(data) > limit {
		return "", errors.New("App profile exceeds 8 KiB.")
	}
	return string(data), nil
}

// SaveAppProfile publishes the profile last. The directory lock serializes
// Mica saves and removals. Exclusive renames protect existing client files.
func (l Layout) SaveAppProfile(p connect.Profile) error {
	return l.saveAppProfile(p, nil)
}

// UpdateAppProfile replaces only the selection reviewed by the user.
func (l Layout) UpdateAppProfile(old, next connect.Profile) error {
	if old.App != next.App {
		return errors.New("Cannot change the app for a saved profile.")
	}
	return l.saveAppProfile(next, &old)
}

func (l Layout) saveAppProfile(p connect.Profile, old *connect.Profile) (err error) {
	data, err := p.Content()
	if err != nil {
		return err
	}
	dir, err := l.appDirectory(p.App, old == nil)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, dir.Close()) }()
	fd := int(dir.Fd())
	if err = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return err
	}
	if old != nil {
		if err = verifyAppProfile(dir, *old); err != nil {
			return err
		}
	}
	changeCatalog := p.App == "codex" && (old == nil || old.Context != p.Context)
	if changeCatalog {
		if err = publishAppFile(dir, connect.CodexCatalog, p.Catalog(), old != nil); err != nil {
			return err
		}
	}
	if err = publishAppFile(dir, p.Filename(), data, old != nil); err != nil {
		if changeCatalog {
			if old == nil {
				err = errors.Join(err, unix.Unlinkat(fd, connect.CodexCatalog, 0))
			} else {
				err = errors.Join(err, publishAppFile(dir, connect.CodexCatalog, old.Catalog(), true))
			}
		}
		return err
	}
	return dir.Sync()
}

func publishAppFile(dir *os.File, dest, data string, replace bool) (err error) {
	file, name, err := privateTemp(dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, removeTemp(dir, name)) }()
	_, err = file.WriteString(data)
	if err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	fd := int(dir.Fd())
	if replace {
		return unix.Renameat(fd, name, fd, dest)
	}
	return renameExclusive(fd, name, fd, dest)
}

// RemoveAppProfile rechecks the exact selection under the directory lock.
// Client keys, history and all unrelated files stay in place.
func (l Layout) RemoveAppProfile(p connect.Profile) (err error) {
	dir, err := l.appDirectory(p.App, false)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, dir.Close()) }()
	fd := int(dir.Fd())
	if err = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return err
	}
	if err = verifyAppProfile(dir, p); err != nil {
		return err
	}
	if err = unix.Unlinkat(fd, p.Filename(), 0); err != nil {
		return err
	}
	if p.App == "codex" {
		if err = unix.Unlinkat(fd, connect.CodexCatalog, 0); err != nil {
			return err
		}
	}
	return dir.Sync()
}

func verifyAppProfile(dir *os.File, p connect.Profile) error {
	current, err := readAppProfile(dir, p.App)
	if err != nil {
		return err
	}
	if current != p {
		return errors.New("App profile changed. Open it again.")
	}
	return nil
}

// LLMKey reads only the Controller alias in the dedicated LLM directory.
// An absent file or alias returns an empty key.
func (l Layout) LLMKey(p connect.Profile) (_ string, err error) {
	dir, err := l.appDirectory("llm", false)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, dir.Close()) }()
	keys, err := llmKeys(dir)
	return keys[p.LLMKeyName()], err
}

func llmKeys(dir *os.File) (map[string]string, error) {
	data, err := readAppFile(dir, "keys.json")
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	var keys map[string]string
	if err != nil || json.Unmarshal([]byte(data), &keys) != nil || keys == nil {
		return nil, errors.New("Check permissions and contents of Apps/llm/keys.json.")
	}
	return keys, nil
}

// SaveLLMKey needs separate consent. LLM cannot use an environment key for
// custom endpoints. Keep its other aliases and never edit the default store.
func (l Layout) SaveLLMKey(p connect.Profile, key string) error {
	if key == "" {
		return errors.New("Enter the API key.")
	}
	return l.updateLLMKey(p, key)
}

// ForgetLLMKey removes only the current profile's alias. A missing key is
// already forgotten. Never create a file during removal.
func (l Layout) ForgetLLMKey(p connect.Profile) error {
	return l.updateLLMKey(p, "")
}

func (l Layout) updateLLMKey(p connect.Profile, key string) (err error) {
	if p.App != "llm" || !strings.HasPrefix(p.Base, "https://") {
		return errors.New("Choose an HTTPS Controller for LLM.")
	}
	dir, err := l.appDirectory("llm", false)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, dir.Close()) }()
	fd := int(dir.Fd())
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return err
	}
	if err := verifyAppProfile(dir, p); err != nil {
		return err
	}
	keys, err := llmKeys(dir)
	if err != nil {
		return err
	}
	replace := keys != nil
	name := p.LLMKeyName()
	if key == "" {
		if _, exists := keys[name]; !exists {
			return nil
		}
		delete(keys, name)
	} else {
		if !replace {
			keys = make(map[string]string)
		}
		keys[name] = key
	}
	data, err := json.MarshalIndent(keys, "", "  ")
	if err != nil || len(data) > 8<<10 {
		return errors.New("Check the size of Apps/llm/keys.json.")
	}
	if err := publishAppFile(dir, "keys.json", string(data), replace); err != nil {
		return err
	}
	return dir.Sync()
}
