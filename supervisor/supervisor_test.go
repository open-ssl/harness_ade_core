package supervisor

import "testing"

func TestTeams(t *testing.T) {
	if s := Build(Supervisor, true); len(s.Roles) != 3 || s.Roles[1].Tier != "mid" {
		t.Fatalf("%+v", s)
	}
	if s := Build(Supervisor, false); len(s.Roles) != 1 {
		t.Fatal("read-only supervisor has no executors")
	}
	if g := Build(General, true); len(g.Roles) != 1 || g.Roles[0].Tier != "light" {
		t.Fatal("general mode: helper only")
	}
}
