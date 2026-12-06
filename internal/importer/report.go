package importer

import "github.com/ailelix/AgenTavern/internal/model"

type reportBuilder struct {
	report model.ImportReport
}

func (rb *reportBuilder) addWarning(msg string) {
	if msg != "" {
		rb.report.Warnings = append(rb.report.Warnings, msg)
	}
}

func (rb *reportBuilder) addWarnings(msgs ...string) {
	for _, m := range msgs {
		rb.addWarning(m)
	}
}

func (rb *reportBuilder) addMacroHits(hits ...model.MacroHit) {
	rb.report.UnsupportedMacros = append(rb.report.UnsupportedMacros, hits...)
}

func (rb *reportBuilder) build() model.ImportReport {
	return rb.report
}
