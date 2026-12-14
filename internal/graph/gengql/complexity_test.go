package gengql

import (
	"testing"

	"github.com/nais/api/internal/graph/pagination"
)

func TestV0sComplexityUsesLastWhenBothSizesAreSupplied(t *testing.T) {
	root := NewComplexityRoot()
	const childComplexity = 3
	before := &pagination.Cursor{Offset: 200}
	for _, tt := range []struct {
		first int
		last  int
	}{
		{first: 0, last: 200},
		{first: 1, last: 200},
		{first: 200, last: 2},
	} {
		page, err := pagination.ParsePage(&tt.first, nil, &tt.last, before)
		if err != nil {
			t.Fatal(err)
		}
		want := int(page.Limit()) * childComplexity
		for name, got := range map[string]int{
			"findings":           root.Query.VulnerabilityFindings(childComplexity, nil, &tt.first, nil, &tt.last, before, nil),
			"suppressions":       root.Query.VulnerabilitySuppressions(childComplexity, nil, &tt.first, nil, &tt.last, before),
			"vulnerabilities":    root.VulnerabilityFindingConnection.Vulnerabilities(childComplexity, &tt.first, nil, &tt.last, before, nil),
			"affected workloads": root.VulnerabilityFindingConnection.AffectedWorkloads(childComplexity, &tt.first, nil, &tt.last, before),
		} {
			if got != want {
				t.Errorf("%s with first=%d, last=%d: complexity=%d, want %d", name, tt.first, tt.last, got, want)
			}
		}
	}
}
