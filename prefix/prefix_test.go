package prefix

import (
	"slices"
	"strings"
	"testing"
)

func TestModeSwitchKeepsPrefix(t *testing.T) {
	snap, r := Stabilize(nil, Turn{ModeID: "code", System: "core\n\nedit rules"}, false, 1)
	if r.Kept {
		t.Fatal("first turn takes a snapshot")
	}
	snap, r = Stabilize(snap, Turn{ModeID: "qa", ModeLabel: "Q&A", System: "core\n\nread-only rules", Tools: []string{"Read", "Bash"}, Deny: []string{"Edit"}}, true, 2)
	if r.System != "core\n\nedit rules" || r.Tools != nil || r.Widened {
		t.Fatalf("prefix changed: %+v", r)
	}
	if !r.Guard.Blocks("Edit") || r.Guard.Blocks("Read") || r.Guard.Blocks("mcp__x__y") {
		t.Fatalf("guard: %+v", r.Guard)
	}
	if !slices.ContainsFunc(r.Notes, func(n string) bool { return strings.Contains(n, "read-only rules") }) {
		t.Fatalf("new mode rules go to the message: %v", r.Notes)
	}
}

func TestWidenOnce(t *testing.T) {
	snap, _ := Stabilize(nil, Turn{ModeID: "qa", Tools: []string{"Read"}, Deny: []string{"Edit"}}, false, 1)
	snap, r := Stabilize(snap, Turn{ModeID: "code", Caps: map[string]bool{"supervisor": true}}, true, 2)
	if !r.Widened || r.Tools != nil || len(r.Deny) != 0 || !r.Caps["supervisor"] {
		t.Fatalf("%+v", r)
	}
	_, r = Stabilize(snap, Turn{ModeID: "code", Caps: map[string]bool{"supervisor": true}}, true, 3)
	if r.Widened {
		t.Fatal("widening happens once")
	}
}

func TestColdTakesSnapshot(t *testing.T) {
	snap, _ := Stabilize(nil, Turn{ModeID: "code", System: "a"}, false, 1)
	snap, r := Stabilize(snap, Turn{ModeID: "qa", System: "b"}, false, 2)
	if r.Kept || snap.ModeID != "qa" || r.System != "b" {
		t.Fatalf("%+v", r)
	}
}

func TestWithNotes(t *testing.T) {
	if WithNotes("hi", nil) != "hi" || !strings.HasSuffix(WithNotes("hi", []string{"x"}), "<turn-context>\nx\n</turn-context>") {
		t.Fatal("notes")
	}
}
