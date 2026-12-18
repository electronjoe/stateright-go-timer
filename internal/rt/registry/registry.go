package registry

import (
	"fmt"

	"github.com/electronjoe/stateright-go-timer/internal/rt"
	"github.com/electronjoe/stateright-go-timer/internal/rt/cl611496"
	"github.com/electronjoe/stateright-go-timer/internal/rt/cl617497"
	"github.com/electronjoe/stateright-go-timer/internal/rt/cl620136"
	"github.com/electronjoe/stateright-go-timer/internal/rt/cl621616"
	"github.com/electronjoe/stateright-go-timer/internal/rt/cl811520"
	"github.com/electronjoe/stateright-go-timer/internal/rt/cl811520cas"
	"github.com/electronjoe/stateright-go-timer/internal/rt/go1230"
)

// All returns all 7 runtime/time.go revisions in chronological order:
// 5 merged upstream commits + pending Gerrit CL 811520 + proposed CAS refinement.
func All() []rt.Factory {
	return []rt.Factory{
		go1230.Factory,
		cl611496.Factory,
		cl617497.Factory,
		cl620136.Factory,
		cl621616.Factory,
		cl811520.Factory,
		cl811520cas.Factory,
	}
}

// ByName looks up a revision factory by short name.
func ByName(name string) (rt.Factory, error) {
	for _, f := range All() {
		if f.Meta.Name == name {
			return f, nil
		}
	}
	return rt.Factory{}, fmt.Errorf("unknown revision %q (valid: go1230, cl611496, cl617497, cl620136, cl621616, cl811520, cl811520cas)", name)
}
