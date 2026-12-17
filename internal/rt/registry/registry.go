package registry

import (
	"fmt"

	"github.com/electronjoe/stateright-go-timer/internal/rt"
	"github.com/electronjoe/stateright-go-timer/internal/rt/cl611496"
	"github.com/electronjoe/stateright-go-timer/internal/rt/cl617497"
	"github.com/electronjoe/stateright-go-timer/internal/rt/cl620136"
	"github.com/electronjoe/stateright-go-timer/internal/rt/cl621616"
	"github.com/electronjoe/stateright-go-timer/internal/rt/go1230"
)

// All returns all 5 verbatim upstream Go runtime/time.go revisions in chronological order.
func All() []rt.Factory {
	return []rt.Factory{
		go1230.Factory,
		cl611496.Factory,
		cl617497.Factory,
		cl620136.Factory,
		cl621616.Factory,
	}
}

// ByName looks up a revision factory by short name.
func ByName(name string) (rt.Factory, error) {
	for _, f := range All() {
		if f.Meta.Name == name {
			return f, nil
		}
	}
	return rt.Factory{}, fmt.Errorf("unknown revision %q (valid: go1230, cl611496, cl617497, cl620136, cl621616)", name)
}
