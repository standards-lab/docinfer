package pipelinetest

import (
	"testing"

	"github.com/standards-lab/docinfer"
)

// Documenting returns the options of a run that extracts [TheExtract] from the whole document.
func Documenting(final bool) docinfer.Options {
	return docinfer.Options{Document: new(TheExtract), Final: final}
}

// TheDocument returns o's one document-scoped inference, failing t unless there is exactly one,
// yielded last before the counts, an extraction of [InputPart].
func TheDocument(t *testing.T, o Outcome) docinfer.Inference {
	t.Helper()
	var (
		found []docinfer.Inference
		at    int
	)
	for i, r := range o.All {
		if r.Inference != nil && r.Inference.Scope == docinfer.ScopeDocument {
			found, at = append(found, *r.Inference), i
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d scoped inferences, want the document's alone", len(found))
	}
	if at != len(o.All)-2 || o.All[len(o.All)-1].Done == nil {
		t.Errorf("the document's inference is result %d of %d, want the last before the counts", at, len(o.All))
	}
	inf := found[0]
	if inf.Scope != docinfer.ScopeDocument || inf.Capability != docinfer.CapabilityExtraction || inf.Part != InputPart.ID {
		t.Errorf("document inference: scope %q, capability %q, part %q; want document, extraction, %q",
			inf.Scope, inf.Capability, inf.Part, InputPart.ID)
	}
	return inf
}
