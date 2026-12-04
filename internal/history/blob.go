package history

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
)

func ValidHash(hash string) bool {
	if len(hash) != 64 {
		return false
	}
	_, err := hex.DecodeString(hash)
	return err == nil
}

func (s *Store) blobPath(hash string) string {
	if !ValidHash(hash) {
		return ""
	}
	return filepath.Join(s.blobs, hash+".png")
}

func (s *Store) ReadBlob(hash string, limit int64) ([]byte, error) {
	s.files.Lock()
	defer s.files.Unlock()
	path := s.blobPath(hash)
	stat, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if stat.Size() > limit {
		return nil, errors.New("image exceeds sync limit")
	}
	return os.ReadFile(path)
}

func (s *Store) prepareBlob(item Upload, data []byte) (any, error) {
	if item.Kind != "image" {
		return nil, nil
	}
	path := s.blobPath(item.Hash)
	if path == "" {
		return nil, errors.New("invalid image hash")
	}
	if _, err := os.Stat(path); err == nil {
		return path, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if _, err := png.DecodeConfig(bytes.NewReader(data)); err != nil {
		return nil, fmt.Errorf("invalid image: %w", err)
	}
	tmp, err := os.CreateTemp(s.blobs, "*.tmp")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	return path, os.Rename(tmp.Name(), path)
}
