package engine

import (
	"testing"

	"github.com/open-ssl/harness_ade_core/session"
)

func TestExampleConfig(t *testing.T) {
	cfg, err := LoadConfig("../examples/config.json")
	if err != nil {
		t.Fatal(err)
	}
	e, err := New(cfg, &session.FileStore{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if len(e.providers) != 3 || len(e.chain) != 1 || cfg.Profiles["group-chat"].Router != "chat" {
		t.Fatalf("%+v", cfg)
	}
}
