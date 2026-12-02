package iam

import (
	"fmt"
	"io"
	"strconv"

	"github.com/nais/api/internal/graph/ident"
	"github.com/nais/api/internal/graph/model"
	"github.com/nais/api/internal/slug"
)

type ViewerAccessDecision string

const (
	ViewerAccessDecisionAllowed              ViewerAccessDecision = "ALLOWED"
	ViewerAccessDecisionDenied               ViewerAccessDecision = "DENIED"
	ViewerAccessDecisionUnresolvedAttributes ViewerAccessDecision = "UNRESOLVED_ATTRIBUTES"
)

func (e ViewerAccessDecision) IsValid() bool {
	switch e {
	case ViewerAccessDecisionAllowed, ViewerAccessDecisionDenied, ViewerAccessDecisionUnresolvedAttributes:
		return true
	default:
		return false
	}
}

func (e ViewerAccessDecision) String() string {
	return string(e)
}

func (e *ViewerAccessDecision) UnmarshalGQL(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("enums must be strings")
	}
	*e = ViewerAccessDecision(s)
	if !e.IsValid() {
		return fmt.Errorf("%s is not a valid ViewerAccessDecision", s)
	}
	return nil
}

func (e ViewerAccessDecision) MarshalGQL(w io.Writer) {
	_, _ = fmt.Fprint(w, strconv.Quote(string(e)))
}

type ViewerAccessCheckInput struct {
	Permission             string                 `json:"permission"`
	TargetID               *ident.Ident           `json:"targetID,omitempty"`
	TeamSlug               *slug.Slug             `json:"teamSlug,omitempty"`
	EnvironmentName        *string                `json:"environmentName,omitempty"`
	ResourceName           *string                `json:"resourceName,omitempty"`
	ProposedLabels         []*model.ResourceLabel `json:"proposedLabels,omitempty"`
	RequireDirectTeamGrant bool                   `json:"requireDirectTeamGrant"`
	CheckAvailability      bool                   `json:"checkAvailability"`
}

type ViewerAccessStatus struct {
	Permission   string               `json:"permission"`
	Allowed      bool                 `json:"allowed"`
	Decision     ViewerAccessDecision `json:"decision"`
	Preview      bool                 `json:"preview"`
	Availability *AccessAvailability  `json:"availability,omitempty"`
}

func DecisionToViewerStatus(perm string, dec Decision) *ViewerAccessStatus {
	var vDec ViewerAccessDecision
	switch dec.Status {
	case DecisionAllowed:
		vDec = ViewerAccessDecisionAllowed
	case DecisionUnresolved:
		vDec = ViewerAccessDecisionUnresolvedAttributes
	default:
		vDec = ViewerAccessDecisionDenied
	}
	return &ViewerAccessStatus{
		Permission: perm,
		Allowed:    dec.Allowed && vDec == ViewerAccessDecisionAllowed,
		Decision:   vDec,
	}
}
