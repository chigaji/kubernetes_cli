// Package diagnostic defines structured, non-fatal findings emitted by pipeline stages.
package diagnostic

// Severity describes the effect of a diagnostic.
type Severity string

const (
	SeverityInfo    Severity = "info"
	SeverityWarning Severity = "warning"
	SeverityError   Severity = "error"
)

// Diagnostic is a structured finding that is safe to show to an operator.
type Diagnostic struct {
	Code       string
	Severity   Severity
	Message    string
	File       string
	FieldPath  string
	Line       int
	Column     int
	Service    string
	Suggestion string
}
