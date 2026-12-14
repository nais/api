package api

import (
	"errors"
	"testing"

	"github.com/nais/api/internal/cost/costsql"
	"github.com/nais/api/internal/cost/costupdater"
	"github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/mock"
)

func TestRunCostUpdateJobWithoutTeams(t *testing.T) {
	for _, tt := range []struct {
		name    string
		listErr error
		want    bool
	}{
		{name: "empty team list is a success", want: true},
		{name: "team lookup error is a failure", listErr: errors.New("database unavailable")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			logger, _ := test.NewNullLogger()
			querier := costsql.NewMockQuerier(t)
			querier.EXPECT().ListTeamSlugsForCostUpdater(mock.Anything).Return(nil, tt.listErr).Once()
			updater := costupdater.NewCostUpdater(nil, querier, "test", logger)

			if got := runCostUpdateJob(t.Context(), updater, logger); got != tt.want {
				t.Errorf("runCostUpdateJob() = %t, want %t", got, tt.want)
			}
		})
	}
}
