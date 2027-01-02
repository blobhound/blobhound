package client

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Fields are stored inside authenticated metadata. A reader can use the same
// fields as exact constraints without disclosing their values to the service.
type Fields struct {
	Project  string   `json:"project,omitempty" jsonschema:"Project name or slug."`
	Kind     string   `json:"kind,omitempty" jsonschema:"Document type (report, dataset, invoice, receipt, contract, proposal, notes, plan, spec, code, design, presentation, media or other)."`
	Period   string   `json:"period,omitempty" jsonschema:"Year, quarter or month (YYYY, YYYY-Q1 to YYYY-Q4 or YYYY-MM)."`
	FileDate string   `json:"file_date,omitempty" jsonschema:"Document date (YYYY-MM-DD)."`
	Tags     []string `json:"tags,omitempty" jsonschema:"Topics or entities. A search requires all supplied tags."`
	Source   string   `json:"source,omitempty" jsonschema:"Source conversation ID or URL."`
}

type Metadata struct {
	Fields
	Name        string `json:"name,omitempty" jsonschema:"Stored filename. Defaults to the local basename on upload."`
	Description string `json:"description,omitempty" jsonschema:"What the file contains and why it matters."`
}

var Kinds = []string{"report", "dataset", "invoice", "receipt", "contract", "proposal", "notes", "plan", "spec", "code", "design", "presentation", "media", "other"}

var validPeriod = regexp.MustCompile(`^[0-9]{4}(-(Q[1-4]|0[1-9]|1[0-2]))?$`)

func checkDate(field, value string) error {
	if value != "" {
		if _, err := time.Parse(time.DateOnly, value); err != nil {
			return fmt.Errorf("%s must be a valid YYYY-MM-DD date", field)
		}
	}
	return nil
}

func (f *Fields) normalize() error {
	f.Project = strings.TrimSpace(f.Project)
	f.Source = strings.TrimSpace(f.Source)
	f.Kind = strings.ToLower(strings.TrimSpace(f.Kind))
	f.Period = strings.ToUpper(strings.TrimSpace(f.Period))
	if f.Kind != "" && !slices.Contains(Kinds, f.Kind) {
		return fmt.Errorf("kind must be one of %s", strings.Join(Kinds, ", "))
	}
	if f.Period != "" && !validPeriod.MatchString(f.Period) {
		return errors.New("period must be a year, quarter or month (2026, 2026-Q3 or 2026-09)")
	}
	if err := checkDate("file_date", f.FileDate); err != nil {
		return err
	}
	f.Tags = slices.Clone(f.Tags)
	for i, tag := range f.Tags {
		f.Tags[i] = strings.TrimSpace(tag)
		if f.Tags[i] == "" {
			return errors.New("tags must not be empty")
		}
	}
	return nil
}
