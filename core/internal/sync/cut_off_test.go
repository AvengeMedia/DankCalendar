package sync_test

import (
	"context"
	"errors"
	"fmt"

	"github.com/stretchr/testify/mock"

	"github.com/duxlabs-dev/dux-calendar/core/internal/calendar"
)

// pagedServer hands out a calendar in ten pages of one event each, and fails
// whenever it has answered a few times.
type pagedServer struct{ left int }

func (s *EngineSuite) pagedProvider(answers int) *pagedServer {
	server := &pagedServer{left: answers}
	provider := s.registerProvider()
	provider.EXPECT().ListCalendars(mock.Anything).Return([]calendar.Calendar{{RemoteID: "cal-1", Name: "Main"}}, nil)
	provider.EXPECT().Close().Return(nil)
	provider.EXPECT().Sync(mock.Anything, mock.Anything, mock.Anything).RunAndReturn(func(_ context.Context, _ calendar.Calendar, c calendar.SyncCursor) (*calendar.SyncResult, error) {
		if server.left == 0 {
			return nil, errors.New("connection lost")
		}
		server.left--
		n := 1
		_, _ = fmt.Sscanf(c.Token, "page-%d", &n)
		result := &calendar.SyncResult{FullSnapshot: true, Changes: []calendar.EventChange{upsertChange(fmt.Sprintf("ev-%02d", n), calendar.EventConfirmed)}}
		result.Cursor.Token = "done"
		if n < 10 {
			result.Cursor.Token, result.More = fmt.Sprintf("page-%d", n+1), true
		}
		return result, nil
	})
	return server
}

func (s *EngineSuite) TestSnapshotThatIsCutOffAgainAndAgainGetsDone() {
	cal := s.seedCalendar("cal-1")
	s.seedEvent(cal.ID, "gone")
	server := s.pagedProvider(3)

	want := []string{"gone"}
	for n := range 10 {
		want = append(want, fmt.Sprintf("ev-%02d", n+1))
	}
	for i := range 4 {
		server.left = 3
		s.Require().NoError(s.engine.SyncAccount(s.ctx, s.account))
		if i < 3 {
			s.ElementsMatch(want[:1+3*(i+1)], s.listUIDs(), "nothing is deleted before the last page")
		}
	}
	s.ElementsMatch(want[1:], s.listUIDs())
}
