package tray

// Shared by every Go harness skill. .agents/fv/fv-harness writes this
// file into the package under test with the package name filled in, so
// go test ./... never builds it.

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

// fvProps records which properties a harness checked and the first
// counterexample for each. Known findings are properties the current
// code is known to break: they must fail, and a pass is reported as
// FIXED? so the skill gets updated.
type fvProps struct {
	t      *testing.T
	names  []string
	known  map[string]bool
	failed map[string]string
	only   string
	checks int
}

func fvNewProps(t *testing.T, names []string, known ...string) *fvProps {
	p := &fvProps{t: t, names: names, known: make(map[string]bool), failed: make(map[string]string), only: os.Getenv("FV_ONLY")}
	fvCurrent = p
	for _, k := range known {
		if !slices.Contains(names, k) {
			t.Fatalf("known finding %v is not a property", k)
		}
		p.known[k] = true
	}
	if p.only != "" && !slices.Contains(names, p.only) {
		t.Fatalf("FV_ONLY=%v is not a property of this harness", p.only)
	}
	return p
}

// fvCurrent is the harness's properties, so that fvExplore can stop
// once the one property a run checks has failed.
var fvCurrent *fvProps

// wants reports whether name is checked in this run.
func (p *fvProps) wants(name string) bool {
	return p.only == "" || p.only == name
}

// check records a counterexample for name if ok is false and name has
// none yet. Explorers walk breadth first, so the first one is shortest.
func (p *fvProps) check(name string, ok bool, format string, args ...any) {
	if !slices.Contains(p.names, name) {
		p.t.Fatalf("check of unknown property %v", name)
	}
	p.checks++
	if ok || !p.wants(name) {
		return
	}
	if _, seen := p.failed[name]; !seen {
		p.failed[name] = fmt.Sprintf(format, args...)
	}
	if p.only != "" {
		// A run of one property is over at its first failure. Stop
		// before the broken code can go on to crash the process, as a
		// GObject freed one reference early does.
		p.report()
		os.Exit(1)
	}
}

// report prints one line per property and fails the test on a new
// break or a known finding that no longer fails.
func (p *fvProps) report() {
	var pass []string
	bad := false
	for _, name := range p.names {
		if !p.wants(name) {
			continue
		}
		why, failed := p.failed[name]
		switch {
		case failed && p.known[name] && p.only == "":
			fmt.Printf("KNOWN FINDING still present: %v\n    %v\n", name, indent(why))
		case failed:
			fmt.Printf("FAIL  %v\n    %v\n", name, indent(why))
			bad = true
		case p.known[name] && p.only == "":
			fmt.Printf("FIXED? %v now holds. Confirm the fix with a test, then remove it from the known findings in the harness and SKILL.md.\n", name)
			bad = true
		default:
			pass = append(pass, name)
		}
	}
	if len(pass) > 0 {
		fmt.Printf("PASS  %v\n", strings.Join(pass, " "))
	}
	fmt.Printf("checked %d property evaluations\n", p.checks)
	if bad {
		p.t.Fail()
	}
}

func indent(s string) string {
	return strings.ReplaceAll(s, "\n", "\n    ")
}

// fvExplore walks every sequence of ops up to depth breadth first. Each
// sequence is replayed on a fresh world from newWorld, so every step
// runs the package's own code and nothing is cloned. A world whose
// fingerprint was already seen is not extended. step runs the op and
// checks the properties after it; it gets the sequence so far for the
// counterexample. done releases a world, and may be nil.
func fvExplore[W any](t *testing.T, depth int, ops []string, newWorld func() W, step func(w W, op string, seq []string), fingerprint func(W) string, done func(W)) {
	type node struct{ seq []string }
	seen := map[string]bool{}
	frontier := []node{{}}
	states := 0
	for d := 0; d < depth && len(frontier) > 0; d++ {
		var next []node
		for _, n := range frontier {
			for _, op := range ops {
				seq := append(slices.Clone(n.seq), op)
				w := newWorld()
				for i, o := range seq {
					step(w, o, seq[:i+1])
				}
				fp := fingerprint(w)
				if done != nil {
					done(w)
				}
				if p := fvCurrent; p != nil && p.only != "" && len(p.failed) > 0 {
					// The run checks one property and it has failed, so
					// the rest of the walk can't change the result.
					fmt.Printf("explored %d distinct states to depth %d, stopping at the first failure of %v\n", states, d+1, p.only)
					return
				}
				if seen[fp] {
					continue
				}
				seen[fp] = true
				states++
				next = append(next, node{seq})
			}
		}
		frontier = next
	}
	fmt.Printf("explored %d distinct states to depth %d\n", states, depth)
}
