// Package sarif renders a report as SARIF 2.1.0 so findings can be uploaded
// to GitHub code scanning (or any SARIF viewer) from CI.
package sarif

import (
	"encoding/json"
	"io"

	"github.com/vinayaga97/warden/analyzer/internal/engine"
	"github.com/vinayaga97/warden/analyzer/internal/rules"
)

type log struct {
	Schema  string `json:"$schema"`
	Version string `json:"version"`
	Runs    []run  `json:"runs"`
}

type run struct {
	Tool    tool     `json:"tool"`
	Results []result `json:"results"`
}

type tool struct {
	Driver driver `json:"driver"`
}

type driver struct {
	Name           string `json:"name"`
	InformationURI string `json:"informationUri,omitempty"`
	Rules          []rule `json:"rules"`
}

type rule struct {
	ID               string  `json:"id"`
	ShortDescription message `json:"shortDescription"`
	FullDescription  message `json:"fullDescription"`
	Help             message `json:"help"`
}

type message struct {
	Text string `json:"text"`
}

type result struct {
	RuleID       string        `json:"ruleId"`
	Level        string        `json:"level"`
	Message      message       `json:"message"`
	Locations    []location    `json:"locations,omitempty"`
	Suppressions []suppression `json:"suppressions,omitempty"`
}

type location struct {
	PhysicalLocation physical `json:"physicalLocation"`
}

type physical struct {
	ArtifactLocation artifact `json:"artifactLocation"`
	Region           *region  `json:"region,omitempty"`
}

type artifact struct {
	URI string `json:"uri"`
}

type region struct {
	StartLine int `json:"startLine"`
}

type suppression struct {
	Kind          string `json:"kind"`
	Justification string `json:"justification,omitempty"`
}

func level(s rules.Severity) string {
	switch s {
	case rules.SeverityError:
		return "error"
	case rules.SeverityWarning:
		return "warning"
	default:
		return "note"
	}
}

// Write encodes rep as SARIF to w.
func Write(w io.Writer, rep *engine.Report) error {
	d := driver{Name: "warden", Rules: []rule{}}
	for _, id := range rep.RulesRun {
		r, ok := rules.Get(id)
		if !ok {
			continue
		}
		m := r.Meta()
		d.Rules = append(d.Rules, rule{
			ID:               m.ID,
			ShortDescription: message{m.Title},
			FullDescription:  message{m.Rationale},
			Help:             message{m.Remediation},
		})
	}
	results := make([]result, 0, len(rep.Findings))
	for _, f := range rep.Findings {
		res := result{RuleID: f.RuleID, Level: level(f.Severity), Message: message{f.Message}}
		uri := f.Path
		if uri == "" {
			uri = "." // repo-level finding
		}
		loc := location{PhysicalLocation: physical{ArtifactLocation: artifact{URI: uri}}}
		if f.Line > 0 {
			loc.PhysicalLocation.Region = &region{StartLine: f.Line}
		}
		res.Locations = []location{loc}
		if f.Waived {
			res.Suppressions = []suppression{{Kind: "external", Justification: f.WaiverReason}}
		}
		results = append(results, res)
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(log{
		Schema:  "https://json.schemastore.org/sarif-2.1.0.json",
		Version: "2.1.0",
		Runs:    []run{{Tool: tool{Driver: d}, Results: results}},
	})
}
