//go:build darwin || linux

package store

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/basmanjacks/uaanime/internal/errs"
)

// Lock holds an inter-process flock on path until Close or process exit; busy
// is returned when someone else already holds it, so each caller names the
// conflict in its own words. Never unlink the lock file: a second inode would
// split the lock and both processes would happily "own" it.
func Lock(path string, busy error) (io.Closer, error) {
	// 0755: the path may live inside the download folder, which is a media
	// library the user opens in Finder — not the private 0700 data directory
	// (LockWriter creates that one itself, before calling here).
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	return flock(f, syscall.LOCK_EX, busy)
}

func flock(f *os.File, how int, busy error) (io.Closer, error) {
	if err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, busy
		}
		return nil, fmt.Errorf("lock %s: %w", f.Name(), err)
	}
	return f, nil
}

// ShareFile позначає наявний файл як зайнятий читачем (плеєром) до Close або
// кінця процесу. Лок лежить на самому медіафайлі, а не поруч: він не потребує
// запису в папку, іде за файлом при перейменуванні й зникає разом із процесом.
func ShareFile(path string) (io.Closer, error) { return openLocked(path, syscall.LOCK_SH, nil) }

// ClaimFile займає наявний файл для переносу чи видалення; busy — його хтось
// тримає через ShareFile. ФС без flock (деякі мережеві) не дає відповіді, і
// тоді файл вважається вільним: інакше на такому диску нічого не прибрати.
func ClaimFile(path string, busy error) (io.Closer, error) {
	return openLocked(path, syscall.LOCK_EX, busy)
}

func openLocked(path string, how int, busy error) (io.Closer, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	lock, err := flock(f, how, errFileBusy)
	switch {
	case err == nil:
		return lock, nil
	case errors.Is(err, errFileBusy):
		if busy == nil {
			busy = errFileBusy
		}
		return nil, busy
	case errors.Is(err, syscall.ENOTSUP), errors.Is(err, syscall.EOPNOTSUPP), errors.Is(err, syscall.ENOLCK), errors.Is(err, syscall.EINVAL), errors.Is(err, syscall.EBADF):
		return io.NopCloser(nil), nil
	}
	return nil, err
}

var errFileBusy = errors.New("файл зайнято")

// LockWriter holds the data directory's single writer lease until Close or
// process exit.
func LockWriter(dir string) (io.Closer, error) {
	// Каталог даних приватний: у library.json видно, що людина дивиться.
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	return Lock(filepath.Join(dir, "writer.lock"), errs.ErrStoreBusy)
}
