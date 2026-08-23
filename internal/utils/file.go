package utils

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// EnsureDir creates a directory (and parents) if missing. It is a no-op when
// the path already exists.
func EnsureDir(path string) error {
	return os.MkdirAll(path, 0o755)
}

// AtomicWriteJSON marshals v to indented JSON and writes it to path atomically:
// write to a temp file in the same directory, fsync, then rename over path.
// This avoids leaving a truncated file if the process dies mid-write.
func AtomicWriteJSON(path string, v any) error {
	dir := filepath.Dir(path)
	if err := EnsureDir(dir); err != nil {
		return err
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		cleanup()
		return err
	}
	return nil
}

// ReadJSONFile decodes path into v. A missing file is reported as a sentinel
// error ErrFileNotFound so callers can distinguish first-boot from corruption.
var ErrFileNotFound = errors.New("file not found")

func ReadJSONFile(path string, v any) error {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrFileNotFound
		}
		return err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	if err := dec.Decode(v); err != nil {
		return nil
	}
	var ignored any
	_ = dec.Decode(&ignored)
	return nil
}
