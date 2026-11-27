package graph

import (
	"context"
	"strings"

	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/graph/apierror"
)

func (r *queryResolver) ViewerAccess(ctx context.Context, checks []*iam.ViewerAccessCheckInput) ([]*iam.ViewerAccessStatus, error) {
	if len(checks) == 0 {
		return []*iam.ViewerAccessStatus{}, nil
	}
	if len(checks) > iam.MaxBatchChecks {
		return nil, apierror.Errorf("A maximum of %d access checks can be evaluated in a single request.", iam.MaxBatchChecks)
	}

	principal, err := iam.PrincipalFromContext(ctx)
	if err != nil {
		return nil, err
	}

	results := make([]*iam.ViewerAccessStatus, len(checks))
	var batchReqs []iam.CheckRequest
	var batchIndices []int

	for i, chk := range checks {
		if chk == nil {
			return nil, apierror.Errorf("Access check item at index %d must not be null.", i)
		}
		permName := strings.TrimSpace(chk.Permission)
		spec, ok := iam.LookupPermission(iam.Permission(permName))
		if !ok {
			return nil, apierror.Errorf("Unknown permission %q.", permName)
		}

		req, immediateStatus := buildPreflightCheck(ctx, spec, chk)
		if immediateStatus != nil {
			results[i] = immediateStatus
			continue
		}

		batchReqs = append(batchReqs, req)
		batchIndices = append(batchIndices, i)
	}

	if len(batchReqs) > 0 {
		decisions, err := iam.EvaluateBatch(ctx, principal, batchReqs)
		if err != nil {
			return nil, err
		}
		for j, dec := range decisions {
			idx := batchIndices[j]
			results[idx] = iam.DecisionToViewerStatus(strings.TrimSpace(checks[idx].Permission), dec)
		}
	}

	return results, nil
}
