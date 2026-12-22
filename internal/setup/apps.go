package setup

import (
	"errors"
	"io"
	"os"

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
	file, err := openRegular(int(dir.Fd()), (connect.Profile{App: app}).Filename())
	if err != nil {
		return connect.Profile{}, err
	}
	// The URL is bounded to 2048 bytes and the model ID to 256. Both may
	// appear more than once. Reject unrelated or extended files.
	const limit = 8 << 10
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err = errors.Join(err, file.Close()); err != nil {
		return connect.Profile{}, err
	}
	if len(data) > limit {
		return connect.Profile{}, errors.New("App profile exceeds 8 KiB.")
	}
	return connect.ParseProfile(app, string(data))
}

// SaveAppProfile publishes one private file. A racing save or any existing
// entry fails without replacing that entry.
func (l Layout) SaveAppProfile(p connect.Profile) (err error) {
	data, err := p.Content()
	if err != nil {
		return err
	}
	dir, err := l.appDirectory(p.App, true)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, dir.Close()) }()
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
	if err = renameExclusive(fd, name, fd, p.Filename()); err != nil {
		return err
	}
	return dir.Sync()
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
	current, err := readAppProfile(dir, p.App)
	if err != nil {
		return err
	}
	if current != p {
		return errors.New("App profile changed. Open it again.")
	}
	if err = unix.Unlinkat(fd, p.Filename(), 0); err != nil {
		return err
	}
	return dir.Sync()
}
