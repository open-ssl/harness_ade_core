// Package session: the state the engine keeps per conversation, the same for every host.
package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"

	"github.com/open-ssl/harness_ade_core/prefix"
)

// Session of one conversation (a chat, a bot thread).
type Session struct {
	ID string `json:"id"`
	// ProviderSession: the backend's session id (CLI --resume id), per model key: a model switch
	// resumes the other model's own session instead of re-writing this one's history.
	ProviderSession map[string]string `json:"providerSession,omitempty"`
	ModelKey        string            `json:"modelKey"` // account/model of the last turn
	Tier            string            `json:"tier"`
	Effort          string            `json:"effort"`
	Prefix          *prefix.Snapshot  `json:"prefix,omitempty"`
	ContextTokens   int               `json:"contextTokens"`
	LastAt          int64             `json:"lastAt"` // unix ms of the last turn
	Turns           int               `json:"turns"`
	ToolCalls       int               `json:"toolCalls"`
	HasPlan         bool              `json:"hasPlan"`
	Digest          string            `json:"digest,omitempty"` // latest ctxshare digest (markdown)
}

// WarmTokens: cached context for the current model (0 when the cache has expired).
func (s *Session) WarmTokens(now int64) int {
	if s == nil || s.LastAt == 0 || now-s.LastAt >= prefix.WarmMs {
		return 0
	}
	return s.ContextTokens
}

// Store persists sessions; hosts may bring their own (a DB on a server).
type Store interface {
	Get(id string) (*Session, error)
	Put(s *Session) error
}

// FileStore: one JSON file per session in a directory, atomic writes.
type FileStore struct {
	Dir string
	mu  sync.Mutex
}

func (f *FileStore) path(id string) string { return filepath.Join(f.Dir, id+".json") }

func (f *FileStore) Get(id string) (*Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, err := os.ReadFile(f.path(id))
	if os.IsNotExist(err) {
		return &Session{ID: id}, nil
	}
	if err != nil {
		return nil, err
	}
	var s Session
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

func (f *FileStore) Put(s *Session) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := os.MkdirAll(f.Dir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := f.path(s.ID) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, f.path(s.ID))
}
