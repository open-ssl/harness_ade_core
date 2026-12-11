package limits

import "testing"

func TestBoard(t *testing.T) {
	b := NewBoard()
	b.Observe("b-openai", "openai", 1, Window{Name: "daily", Used: .2})
	b.Observe("a-anthropic", "anthropic", 1, Window{Name: "5h", Used: .1}, Window{Name: "7d", Used: .4})
	b.Pin("b-openai", true)
	all := b.All()
	if all[0].Account != "b-openai" {
		t.Fatal("pinned first")
	}
	if w, _ := b.Highest("a-anthropic"); w.Name != "7d" {
		t.Fatal(w)
	}
}
