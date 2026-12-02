package iam

import (
	"errors"
	"testing"
)

func TestPartialCreationCondition(t *testing.T) {
	for _, tt := range []struct {
		name        string
		condition   string
		environment string
		matches     bool
		unresolved  bool
	}{
		{"false branch even when name is unknown", `resource.name.startsWith("cache-") && resource.environment == "dev"`, "prod", false, false},
		{"true branch even when labels are unknown", `"tier" in resource.labels || resource.environment == "dev"`, "dev", true, false},
		{"unknown labels", `"tier" in resource.labels && resource.environment == "dev"`, "dev", false, true},
		{"unknown name through alias", `[resource].exists(r, r.name == "")`, "dev", false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			matches, err := evalPartialCreationCondition(t.Context(), tt.condition, ResourceAttributes{Environment: tt.environment})
			if matches != tt.matches || errors.Is(err, ErrUnresolvedTarget) != tt.unresolved || (err != nil && !tt.unresolved) {
				t.Errorf("got (%t, %v), want matches=%t, unresolved=%t", matches, err, tt.matches, tt.unresolved)
			}
		})
	}
}
