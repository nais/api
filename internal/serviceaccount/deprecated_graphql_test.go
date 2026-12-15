package serviceaccount

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nais/api/internal/auth/authz"
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/user"
)

func TestDeprecatedGraphQLUsageScope(t *testing.T) {
	ownTeam, otherTeam := new(slug.Slug("mine")), new(slug.Slug("other"))
	for _, tc := range []struct {
		name  string
		actor *authz.Actor
		team  *slug.Slug
		want  bool
	}{
		{name: "same team account", actor: &authz.Actor{User: &ServiceAccount{TeamSlug: ownTeam}}, team: ownTeam, want: true},
		{name: "other team account", actor: &authz.Actor{User: &ServiceAccount{TeamSlug: otherTeam}}, team: ownTeam},
		{name: "team member", actor: &authz.Actor{User: &user.User{}, Roles: []*authz.Role{{Name: "Team member", TargetTeamSlug: ownTeam}}}, team: ownTeam, want: true},
		{name: "other team member", actor: &authz.Actor{User: &user.User{}, Roles: []*authz.Role{{Name: "Team member", TargetTeamSlug: otherTeam}}}, team: ownTeam},
		{name: "tenant admin", actor: &authz.Actor{User: &user.User{Admin: true}}, team: ownTeam, want: true},
		{name: "tenant account not tracked", actor: &authz.Actor{User: &user.User{Admin: true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := canViewDeprecatedGraphQLUsage(tc.actor, &ServiceAccount{TeamSlug: tc.team}); got != tc.want {
				t.Errorf("can view usage: got %t, want %t", got, tc.want)
			}
		})
	}
}

func TestDeprecatedGraphQLTrackerCoalescesObservations(t *testing.T) {
	tracker := &DeprecatedGraphQLTracker{pending: make(map[deprecatedUsageKey]time.Time)}
	key := deprecatedUsageKey{uuid.New(), "Example/old"}
	now := time.Now()
	tracker.add(key, now.Add(-time.Hour))
	tracker.add(key, now)
	tracker.add(key, now.Add(-time.Minute))
	if len(tracker.pending) != 1 || !tracker.pending[key].Equal(now) {
		t.Errorf("expected one observation at %v, got %v", now, tracker.pending)
	}
}
