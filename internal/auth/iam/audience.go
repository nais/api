package iam

import (
	"fmt"
	"io"
	"strconv"
)

// AccessGrantAudience is a group that receives grants, not an authenticated principal.
type AccessGrantAudience string

const (
	AudienceAllUsers    AccessGrantAudience = "ALL_USERS"
	AudienceTenantUsers AccessGrantAudience = "TENANT_USERS"
	AudienceTeamOwners  AccessGrantAudience = "TEAM_OWNERS"
	AudienceTeamMembers AccessGrantAudience = "TEAM_MEMBERS"
)

func (a AccessGrantAudience) valid() bool {
	switch a {
	case AudienceAllUsers, AudienceTenantUsers, AudienceTeamOwners, AudienceTeamMembers:
		return true
	default:
		return false
	}
}

func (a AccessGrantAudience) validateScope(scope ScopeType) error {
	switch a {
	case AudienceAllUsers:
		if scope == ScopeTenant || scope == ScopeTeam {
			return nil
		}
	case AudienceTenantUsers:
		if scope == ScopeTenant {
			return nil
		}
	case AudienceTeamOwners, AudienceTeamMembers:
		if scope == ScopeTeam {
			return nil
		}
	}
	return fmt.Errorf("%w: audience %q cannot receive grants at %s scope", ErrInvalidTarget, a, scope)
}

func (a AccessGrantAudience) label() string {
	switch a {
	case AudienceAllUsers:
		return "all users"
	case AudienceTenantUsers:
		return "all tenant users"
	case AudienceTeamOwners:
		return "team owners"
	case AudienceTeamMembers:
		return "regular team members"
	default:
		return ""
	}
}

func (a *AccessGrantAudience) UnmarshalGQL(v any) error {
	s, ok := v.(string)
	if !ok || !AccessGrantAudience(s).valid() {
		return fmt.Errorf("invalid access grant audience: %v", v)
	}
	*a = AccessGrantAudience(s)
	return nil
}

func (a AccessGrantAudience) MarshalGQL(w io.Writer) {
	_, _ = io.WriteString(w, strconv.Quote(string(a)))
}
