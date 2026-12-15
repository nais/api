package issue

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nais/api/internal/auth/authz"
	"github.com/nais/api/internal/serviceaccount"
	"github.com/nais/api/internal/slug"
)

func TestDeprecatedGraphQLIssuesServiceAccountScope(t *testing.T) {
	ctx := authz.ContextWithAuthenticatedActor(t.Context(), &serviceaccount.ServiceAccount{TeamSlug: new(slug.Slug("mine"))}, nil, authz.AuthServiceAccount)
	for _, tc := range []struct {
		team slug.Slug
		want bool
	}{
		{team: "mine", want: true},
		{team: "other", want: false},
	} {
		got, err := canViewDeprecatedGraphQLIssues(ctx, tc.team)
		if err != nil || got != tc.want {
			t.Errorf("viewing %s: got %t, %v; want %t", tc.team, got, err, tc.want)
		}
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
