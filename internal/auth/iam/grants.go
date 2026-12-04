package iam

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/nais/api/internal/activitylog"
	"github.com/nais/api/internal/auth/iam/iamsql"
	"github.com/nais/api/internal/database"
	"github.com/nais/api/internal/slug"
)

type RecipientGrantScope struct {
	Principal Principal
	Audience  AccessGrantAudience
	Scope     ScopeType
	Team      *slug.Slug
}

func (s RecipientGrantScope) params() (iamsql.ListBindingsInScopeParams, string, error) {
	params := iamsql.ListBindingsInScopeParams{ScopeType: string(s.Scope), ScopeTeamSlug: s.Team}
	kind, recipientKey := string(s.Principal.Kind), ""
	if s.Audience != "" {
		if s.Principal != (Principal{}) {
			return params, "", fmt.Errorf("%w: choose either an individual recipient or an audience", ErrInvalidTarget)
		}
		if err := s.Audience.validateScope(s.Scope); err != nil {
			return params, "", err
		}
		kind = string(s.Audience)
	} else {
		switch s.Principal.Kind {
		case PrincipalUser:
			if s.Principal.UserID != uuid.Nil {
				params.UserID = &s.Principal.UserID
				recipientKey = s.Principal.UserID.String()
			}
		case PrincipalServiceAccount:
			if s.Principal.ServiceAccount != uuid.Nil {
				params.ServiceAccountID = &s.Principal.ServiceAccount
				recipientKey = s.Principal.ServiceAccount.String()
			}
		}
		if recipientKey == "" {
			return params, "", fmt.Errorf("%w: choose a user, service account, or audience", ErrInvalidTarget)
		}
	}
	params.PrincipalKind = &kind
	var team slug.Slug
	if s.Team != nil {
		team = *s.Team
	}
	return params, fmt.Sprintf("iam-grants:%s:%s:%s:%s", kind, recipientKey, s.Scope, team), nil
}

type RecipientGrants struct {
	Bindings []*Binding
	Revision string
}

func (b *Binding) editable() bool {
	return b.Source == BindingSourceManual
}

func readRecipientGrants(ctx context.Context, params iamsql.ListBindingsInScopeParams, key string) (*RecipientGrants, error) {
	bindings, err := listBindings(ctx, params)
	if err != nil {
		return nil, err
	}
	// Prevent changes to managed grants from moving editable grants across pages.
	slices.SortStableFunc(bindings, func(a, b *Binding) int {
		switch {
		case a.editable() == b.editable():
			return 0
		case a.editable():
			return -1
		default:
			return 1
		}
	})
	hash := sha256.New()
	fmt.Fprintln(hash, key)
	for _, binding := range bindings {
		if binding.editable() {
			fmt.Fprintln(hash, binding.ID, binding.Revision)
		}
	}
	return &RecipientGrants{Bindings: bindings, Revision: fmt.Sprintf("%x", hash.Sum(nil))}, nil
}

func ListRecipientGrants(ctx context.Context, actor Principal, scope RecipientGrantScope) (*RecipientGrants, error) {
	if err := AuthorizeBindingRead(ctx, actor, scope.Scope, scope.Team); err != nil {
		return nil, err
	}
	params, key, err := scope.params()
	if err != nil {
		return nil, err
	}
	return readRecipientGrants(ctx, params, key)
}

type DesiredGrant struct {
	BindingID *uuid.UUID
	RoleID    uuid.UUID
	Condition *string
	ExpiresAt *time.Time
}

func SetRecipientGrants(ctx context.Context, actor Principal, scope RecipientGrantScope, revision, revokeReason string, desired []DesiredGrant) (*RecipientGrants, error) {
	params, key, err := scope.params()
	if err != nil {
		return nil, err
	}
	if err := AuthorizeBindingRead(ctx, actor, scope.Scope, scope.Team); err != nil {
		return nil, err
	}

	var result *RecipientGrants
	err = database.Transaction(ctx, func(ctx context.Context) error {
		q, err := db(ctx)
		if err != nil {
			return err
		}
		if err := q.LockRecipientGrants(ctx, key); err != nil {
			return err
		}
		if err := AuthorizeBindingRead(ctx, actor, scope.Scope, scope.Team); err != nil {
			return err
		}
		current, err := readRecipientGrants(ctx, params, key)
		if err != nil {
			return err
		}
		if current.Revision != revision {
			return ErrBindingChanged
		}
		remaining := make(map[uuid.UUID]*Binding)
		for _, binding := range current.Bindings {
			if binding.editable() {
				remaining[binding.ID] = binding
			}
		}

		var teams []slug.Slug
		if scope.Team != nil {
			teams = []slug.Slug{*scope.Team}
		}
		// Check every change against the actor's authority before the save, even when editing their own grants.
		policy, err := loadPolicySnapshot(ctx, actor, teams)
		if err != nil {
			return err
		}
		for _, grant := range desired {
			if grant.BindingID == nil {
				if _, err := grantBinding(ctx, actor, GrantBindingInput{
					Principal: scope.Principal, Audience: scope.Audience, RoleID: grant.RoleID, ScopeType: scope.Scope, TeamSlug: scope.Team,
					ConditionCEL: grant.Condition, ExpiresAt: grant.ExpiresAt,
				}, policy); err != nil {
					return err
				}
				if err := recordGrantActivity(ctx, actor, activitylog.ActivityLogEntryActionAdded, scope, grant.RoleID); err != nil {
					return err
				}
				continue
			}
			binding, ok := remaining[*grant.BindingID]
			if !ok || binding.RoleID != grant.RoleID {
				return fmt.Errorf("%w: each existing grant must be an active editable grant for this recipient, scope, and role", ErrInvalidTarget)
			}
			delete(remaining, binding.ID)
			if grantHasTerms(binding, grant) {
				continue
			}
			if err := updateBinding(ctx, actor, binding, grant, policy); err != nil {
				return err
			}
			if err := recordGrantActivity(ctx, actor, activitylog.ActivityLogEntryActionUpdated, scope, binding.RoleID); err != nil {
				return err
			}
		}

		if len(remaining) > 0 && strings.TrimSpace(revokeReason) == "" {
			return fmt.Errorf("%w: a reason is required to revoke a grant", ErrInvalidTarget)
		}
		for _, binding := range current.Bindings {
			if remaining[binding.ID] != nil {
				if _, err := revokeBinding(ctx, actor, RevokeBindingInput{BindingID: binding.ID, Reason: revokeReason}, policy); err != nil {
					return err
				}
				if err := recordGrantActivity(ctx, actor, activitylog.ActivityLogEntryActionRemoved, scope, binding.RoleID); err != nil {
					return err
				}
			}
		}
		result, err = readRecipientGrants(ctx, params, key)
		return err
	})
	return result, err
}

func grantHasTerms(binding *Binding, desired DesiredGrant) bool {
	condition := func(value *string) string {
		if value == nil {
			return ""
		}
		return strings.TrimSpace(*value)
	}
	if condition(binding.ConditionCEL) != condition(desired.Condition) {
		return false
	}
	if binding.ExpiresAt == nil || desired.ExpiresAt == nil {
		return binding.ExpiresAt == nil && desired.ExpiresAt == nil
	}
	return binding.ExpiresAt.Equal(desired.ExpiresAt.Truncate(time.Microsecond))
}
