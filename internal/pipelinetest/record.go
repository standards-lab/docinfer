package pipelinetest

import (
	"strings"

	"github.com/standards-lab/docproc/dispatch"
)

// PDFPart is a run's input, a PDF, and PDFStage, the stage that outputs its records.
var (
	PDFPart  = dispatch.Part{ID: "/", Name: "plan.pdf", Size: 8192, SHA256: strings.Repeat("d", 64)}
	PDFStage = dispatch.Identity{Name: "document", Version: "1", Config: "c1"}
)
