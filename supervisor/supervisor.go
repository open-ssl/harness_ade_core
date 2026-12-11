// Package supervisor: the provider-independent division of labour.
//
// Supervisor mode: the main (heavy) model owns analysis, planning, design and verification; light
// and mid models only execute well-specified tasks, and every result returns to the main model
// for review. General mode: one model does everything (helpers only for lookups).
package supervisor

import (
	"strings"

	"github.com/open-ssl/harness_ade_core/binding"
)

type Mode string

const (
	General    Mode = "general"
	Supervisor Mode = "supervisor"
)

// Role of a sub-agent; Tier picks its model from the space's binding.
type Role struct {
	Name        string   `json:"name"`
	Tier        string   `json:"tier"`
	Description string   `json:"description"`
	Prompt      string   `json:"prompt"`
	ReadOnly    bool     `json:"readOnly"`
	Tools       []string `json:"tools,omitempty"` // nil = all the session has
}

// Team: the sub-agents and the main agent's instructions.
type Team struct {
	Roles  []Role `json:"roles"`
	System string `json:"system"`
}

const readRule = "Read only what the task needs: search first, then read the relevant ranges."

// Build returns the team for a mode. canEdit: the session may change files.
func Build(m Mode, canEdit bool) Team {
	helper := Role{Name: "helper", Tier: binding.Light, ReadOnly: true, Tools: []string{"Read", "Grep", "Glob", "LS"},
		Description: "Fast lookups: find files, read and summarize code, grep.",
		Prompt:      "Do the small lookup you are given; answer concisely with paths and line numbers. Do not modify files. " + readRule}
	if m != Supervisor {
		return Team{Roles: []Role{helper}, System: `Delegate small lookups to "helper" to save context; keep decisions and edits yourself.`}
	}
	roles := []Role{helper}
	if canEdit {
		roles = append(roles,
			Role{Name: "implementer", Tier: binding.Mid,
				Description: "Executes one concrete, already-decided change (a plan step, tests, a small refactor).",
				Prompt:      "Apply exactly the change you are given, run the tests you are told to, report changed files and the result. If design decisions are needed, stop and say so. " + readRule},
			Role{Name: "reviewer", Tier: binding.Mid, ReadOnly: true, Tools: []string{"Read", "Grep", "Glob", "LS", "Bash"},
				Description: "Reviews a diff for bugs and missed cases; read-only.",
				Prompt:      "Review the change for correctness bugs and missed cases. Report findings with file:line; do not modify files. " + readRule})
	}
	sys := []string{
		"You are the supervisor: you analyse, plan, design and verify. You are the most expensive model, so you do not do routine work yourself.",
		`Delegate by cost: lookups → "helper"; implementing a concrete decided change → "implementer"; reviewing the diff → "reviewer".`,
		"Every executor result comes back to you: check it against the plan before marking the step done; fix yourself only what the executor could not.",
	}
	if !canEdit {
		sys = sys[:1]
		sys = append(sys, `Delegate lookups to "helper"; this mode does not change files.`)
	}
	return Team{Roles: roles, System: strings.Join(sys, " ")}
}
