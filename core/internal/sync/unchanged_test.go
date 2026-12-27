package sync_test

import (
	"context"

	"github.com/stretchr/testify/mock"

	"github.com/duxlabs-dev/dux-calendar/core/ent"
	"github.com/duxlabs-dev/dux-calendar/core/internal/calendar"
)

func (s *EngineSuite) TestUnchangedSnapshotWritesNoEvent() {
	writes, published := 0, 0
	s.repo.Client().Event.Use(func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, m ent.Mutation) (ent.Value, error) {
			writes++
			return next.Mutate(ctx, m)
		})
	})
	s.engine.SetNotifier(func(topic string, _ any) {
		if topic == "events" {
			published++
		}
	})

	provider := s.registerProvider()
	provider.EXPECT().ListCalendars(mock.Anything).Return([]calendar.Calendar{{RemoteID: "cal-1", Name: "Main"}}, nil)
	provider.EXPECT().Close().Return(nil)
	three := []calendar.EventChange{
		upsertChange("ev-1", calendar.EventConfirmed),
		upsertSeriesChange("ev-2", "ev-1"),
		upsertChange("ev-3", calendar.EventConfirmed),
	}
	for _, step := range []struct {
		changes           []calendar.EventChange
		writes, published int
	}{
		{three, 3, 1},
		{three, 0, 0},
		{three[:2], 1, 1},
		{three[:2], 0, 0},
	} {
		provider.EXPECT().Sync(mock.Anything, mock.Anything, mock.Anything).Return(&calendar.SyncResult{FullSnapshot: true, Changes: step.changes}, nil).Once()
		writes, published = 0, 0
		s.Require().NoError(s.engine.SyncAccount(s.ctx, s.account))
		s.Equal(step.writes, writes)
		s.Equal(step.published, published)
	}
	s.ElementsMatch([]string{"ev-1", "ev-2"}, s.listUIDs())
}
