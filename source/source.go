// Package source defines byte locations and structured diagnostics for tooling.
package source

// Range is a half-open interval of UTF-8 byte offsets into the original text.
type Range struct {
	Start int
	End   int
}

// Location identifies a range in a caller-named source.
type Location struct {
	Source string
	Range  Range
}

// Severity is the level of a diagnostic.
type Severity string

const (
	Error   Severity = "error"
	Warning Severity = "warning"
	Info    Severity = "info"
)

// Diagnostic describes an issue. A nil Location means that the check could not
// attribute the issue to a particular range.
type Diagnostic struct {
	Code     string
	Severity Severity
	Message  string
	Location *Location
	Related  []Location
}
