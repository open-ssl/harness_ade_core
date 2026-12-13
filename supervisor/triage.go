package supervisor

// Triage: does a request need the scouts? A narrow request (a named file, a symbol that lives in one
// place, a pointed bug) is faster for one agent that goes straight to the spot: the scouts' fixed
// cost (a plan, parallel processes, a second turn) is about 20 s. A wide one (how a whole path works,
// a refactor, an audit across unfamiliar code) is what scouts are for. Cheap and deterministic: a
// heuristic over the text plus, when the host offers it, how many parts of the project a term touches.

import (
	"regexp"
	"strings"
	"unicode"
)

// UnitOf: the project unit a file belongs to ("internal/agent", "src"); "" for root files and generated dirs.
func UnitOf(file string) string { return unitOf(file) }

var (
	filePathRe  = regexp.MustCompile(`(?i)(?:[\w.\-]+/)*[\w.\-]+\.(?:go|ts|tsx|js|jsx|mjs|py|rs|java|kt|swift|rb|php|c|cc|cpp|h|hpp|cs|sql|md|json|ya?ml|toml|css|scss|html|sh|proto)\b`)
	backtickRe  = regexp.MustCompile("`([^`\\n]{2,80})`")
	quotedRe    = regexp.MustCompile(`[«"“]([^«»"“”\n]{4,80})[»"”]`)
	identRe     = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]{3,}`)
	camelOrSnak = regexp.MustCompile(`[a-z0-9][A-Z]|_[A-Za-z0-9]`)
)

// wideCues: wording that asks for the big picture (lower case; Russian and English).
var wideCues = []string{
	"весь проект", "всего проекта", "по всему", "целиком", "полный путь", "полную картину", "полная картина",
	"архитектур", "как устроен", "как всё устроено", "как все устроено", "обзор", "рефактор", "везде", "все места",
	"все использования", "найди все", "аудит", "карту ", "end-to-end", "end to end", "overview", "architecture",
	"whole project", "entire", "across the", "everywhere", "refactor", "all usages", "audit", "full path",
	"how does the whole", "how everything",
}

var stopWords = map[string]bool{
	"this": true, "that": true, "with": true, "from": true, "have": true, "what": true, "where": true, "which": true,
	"when": true, "does": true, "into": true, "the": true, "and": true, "for": true, "your": true, "will": true,
	"file": true, "line": true, "lines": true, "code": true, "text": true, "list": true, "mode": true,
}

// ExtractTerms: the request's strong terms (backticked, quoted, file paths, camelCase/snake_case
// identifiers: they pin code down) and weak ones (other Latin words of 5+ letters: usually names of
// parts). Order of appearance, no duplicates.
func ExtractTerms(request string) (strong, weak []string) {
	seen := map[string]bool{}
	add := func(dst *[]string, t string) {
		t = strings.TrimSpace(t)
		k := strings.ToLower(t)
		if len(t) < 3 || seen[k] {
			return
		}
		seen[k] = true
		*dst = append(*dst, t)
	}
	for _, m := range backtickRe.FindAllStringSubmatch(request, -1) {
		add(&strong, m[1])
	}
	for _, m := range quotedRe.FindAllStringSubmatch(request, -1) {
		add(&strong, m[1])
	}
	for _, p := range filePathRe.FindAllString(request, -1) {
		add(&strong, p)
	}
	for _, w := range identRe.FindAllString(request, -1) {
		switch {
		case camelOrSnak.MatchString(w):
			add(&strong, w)
		case len(w) >= 5 && !stopWords[strings.ToLower(w)]:
			add(&weak, w)
		}
	}
	return strong, weak
}

// Triage is the decision and its reason (for the log and the chat).
type Triage struct {
	Wide   bool
	Score  int
	Reason string
}

// TriageRequest scores the request: wide cues add, pinpoint signals subtract; wide when the score is positive.
// spread(term) is how many project units a term occurs in (0 = nowhere); nil when the host cannot tell.
func TriageRequest(request string, spread func(term string) int) Triage {
	low := strings.ToLower(request)
	score := 0
	var why []string
	cues := 0
	for _, c := range wideCues {
		if strings.Contains(low, c) {
			cues++
		}
	}
	if cues > 0 {
		score += min(cues, 3) * 2
		why = append(why, "wide wording")
	}
	paths := map[string]bool{}
	for _, p := range filePathRe.FindAllString(request, -1) {
		paths[strings.ToLower(p)] = true
	}
	if n := len(paths); n > 0 {
		score -= 3 * min(n, 2)
		why = append(why, "names a file")
	}
	strong, _ := ExtractTerms(request)
	pinned, spreadOut := 0, 0
	for i, t := range strong {
		if i >= 6 {
			break
		}
		if filePathRe.MatchString(t) {
			continue
		}
		if spread == nil {
			if camelOrSnak.MatchString(t) && !strings.ContainsFunc(t, unicode.IsSpace) {
				pinned++
			}
			continue
		}
		switch n := spread(t); {
		case n == 1:
			pinned++
		case n >= 3:
			spreadOut++
		}
	}
	if pinned > 0 {
		score -= 2 * min(pinned, 2)
		why = append(why, "a symbol or phrase that lives in one place")
	}
	if spreadOut > 0 {
		score++
		why = append(why, "terms spread over several parts")
	}
	if len(strings.Fields(request)) >= 60 {
		score++
		why = append(why, "long request")
	}
	t := Triage{Wide: score >= 1, Score: score}
	if len(why) == 0 {
		t.Reason = "no strong signal: handled directly"
	} else {
		t.Reason = strings.Join(why, ", ")
	}
	return t
}
