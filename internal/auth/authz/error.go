package authz

import "github.com/nais/api/internal/graph/apierror"

var ErrUnauthorized = apierror.Errorf("You are authenticated, but your account is not authorized to perform this action.")
