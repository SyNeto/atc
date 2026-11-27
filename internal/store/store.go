// Package store persiste el mapa topic → message_thread_id en un JSON.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
)

type Store struct {
	path string
	mu   sync.Mutex
	m    map[string]int
}

// Open carga el archivo si existe; si no, empieza vacío.
func Open(path string) (*Store, error) {
	s := &Store{path: path, m: map[string]int{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if len(b) > 0 {
		if err := json.Unmarshal(b, &s.m); err != nil {
			return nil, fmt.Errorf("store %s corrupto: %w", path, err)
		}
	}
	return s, nil
}

func (s *Store) Get(topic string) (int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.m[topic]
	return id, ok
}

func (s *Store) Set(topic string, threadID int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[topic] = threadID
	return s.flush()
}

// DeleteIf borra la entrada solo si sigue apuntando a threadID.
func (s *Store) DeleteIf(topic string, threadID int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m[topic] != threadID {
		return nil
	}
	delete(s.m, topic)
	return s.flush()
}

// flush escribe de forma atómica: archivo temporal en el mismo dir + rename.
func (s *Store) flush() error {
	b, err := json.MarshalIndent(s.m, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.path)
	f, err := os.CreateTemp(dir, ".topics-*.json")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // no-op si el rename funcionó
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
