package ctxshare

import (
	"os"
	"strings"
	"testing"
)

func TestDigest(t *testing.T) {
	d := Digest{ChatID: "c1", Title: "KPI", Model: "opus", Goal: "KPI dashboard", Done: []string{"1. schema"}, Recent: []Turn{{"next?", "doing 2"}}}
	md := d.Markdown()
	for _, s := range Sections {
		if !strings.Contains(md, "## "+s) || !strings.Contains(md, "[[#"+s+"]]") {
			t.Fatalf("section %s missing:\n%s", s, md)
		}
	}
	dir := t.TempDir()
	p, err := d.WriteVault(dir)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != md {
		t.Fatal("vault copy differs")
	}
}
