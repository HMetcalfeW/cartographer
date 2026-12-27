package check

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// ReadBaseline reads the known findings from a report that Report.JSON wrote:
// its findings, and the skips that an earlier baseline took, so that a report
// written with a baseline can replace it.
func ReadBaseline(r io.Reader) ([]Finding, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("read baseline: %w", err)
	}

	// Pointers tell a missing key from a zero value.
	var file struct {
		SchemaVersion *int       `json:"schemaVersion"`
		Findings      *[]Finding `json:"findings"`
		Skipped       []Skip     `json:"skipped"`
	}
	err = json.Unmarshal(data, &file)
	// The decoder's own message names Go types.
	if _, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
		return nil, errors.New("read baseline: not a report from check -o json")
	}
	if err != nil {
		return nil, fmt.Errorf("read baseline: %w", err)
	}
	if file.SchemaVersion == nil {
		return nil, errors.New("read baseline: missing schemaVersion")
	}
	if *file.SchemaVersion != schemaVersion {
		return nil, fmt.Errorf("read baseline: unsupported schemaVersion %d, want %d", *file.SchemaVersion, schemaVersion)
	}
	if file.Findings == nil {
		return nil, errors.New("read baseline: missing findings array")
	}

	known := *file.Findings
	for _, s := range file.Skipped {
		if s.Why == whyBaselined {
			known = append(known, s.Finding)
		}
	}
	for _, f := range known {
		if f.From == "" || f.To == "" || f.Reason == "" {
			return nil, fmt.Errorf("read baseline: entry with from %q, to %q, reason %q needs all three", f.From, f.To, f.Reason)
		}
	}
	return known, nil
}

// Lost counts the entries of baseline that ReadBaseline would not read from r:
// those that r holds neither as a finding nor as a skip that a baseline took.
func (r Report) Lost(baseline []Finding) int {
	kept := make(map[Finding]bool, len(r.Findings))
	for _, f := range r.Findings {
		kept[f] = true
	}
	for _, s := range r.Skipped {
		if s.Why == whyBaselined {
			kept[s.Finding] = true
		}
	}

	lost := 0
	for _, f := range baseline {
		if !kept[f] {
			lost++
		}
	}
	return lost
}
