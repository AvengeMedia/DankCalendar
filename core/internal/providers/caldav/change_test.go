package caldav

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	ical "github.com/emersion/go-ical"
	"github.com/emersion/go-webdav/caldav"
	"github.com/stretchr/testify/require"

	cal "github.com/duxlabs-dev/dux-calendar/core/internal/calendar"
)

const seriesHead = `BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//phone//EN
BEGIN:VTIMEZONE
TZID:Office
BEGIN:STANDARD
DTSTART:19700101T000000
TZOFFSETFROM:+0100
TZOFFSETTO:+0100
END:STANDARD
END:VTIMEZONE
`

const seriesMaster = `BEGIN:VEVENT
UID:s
DTSTAMP:20260101T000000Z
DTSTART;TZID=Europe/Berlin:20260325T100000
DURATION:PT30M
RRULE:FREQ=DAILY;COUNT=9
EXDATE;TZID=Europe/Berlin:20260326T100000
SUMMARY:Daily
X-ROOM;X-FLOOR=2:blue
ATTENDEE;CN=Bob;RSVP=TRUE:mailto:bob@example.org
BEGIN:VALARM
ACTION:DISPLAY
DESCRIPTION:x
TRIGGER:-PT15M
X-SOUND:bell
END:VALARM
BEGIN:VALARM
ACTION:EMAIL
SUMMARY:x
DESCRIPTION:x
ATTENDEE:mailto:bob@example.org
TRIGGER:-PT60M
END:VALARM
END:VEVENT
`

const movedDay = `BEGIN:VEVENT
UID:s
RECURRENCE-ID;TZID=Europe/Berlin:20260327T100000
DTSTAMP:20260101T000000Z
DTSTART;TZID=Office:20260327T150000
DTEND;TZID=Office:20260327T153000
SUMMARY:Moved
X-ROOM:red
END:VEVENT
`

const cancelledDay = `BEGIN:VEVENT
UID:s
RECURRENCE-ID;TZID=Europe/Berlin:20260331T100000
DTSTAMP:20260101T000000Z
DTSTART;TZID=Europe/Berlin:20260331T100000
STATUS:CANCELLED
END:VEVENT
`

const seriesFile = seriesHead + seriesMaster + movedDay + cancelledDay + "END:VCALENDAR\n"

// objectServer holds one object. afterGet is another client that writes between
// reading and writing.
type objectServer struct {
	body     string
	version  int
	afterGet func()
}

func newObjectServer(t *testing.T, body string) (*objectServer, *Provider) {
	s := &objectServer{body: body}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent, _ := io.ReadAll(r.Body)
		etag := fmt.Sprintf(`"%d"`, s.version)
		switch want := r.Header.Get("If-Match"); {
		case r.Method == "PROPFIND" && r.URL.Path == "/":
			writeMultiStatus(w, principalXML)
		case r.Method == "PROPFIND":
			writeMultiStatus(w, homeSetXML)
		case want != "" && want != etag:
			w.WriteHeader(http.StatusPreconditionFailed)
		case r.Method == "GET":
			w.Header().Set("ETag", etag)
			io.WriteString(w, s.body)
			if s.afterGet != nil {
				s.afterGet()
			}
		case r.Method == "PUT":
			s.write(string(sent))
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(server.Close)
	p, err := New(context.Background(), cal.Account{ID: "acc"}, newSecrets(t), server.URL, "user")
	require.NoError(t, err)
	return s, p
}

func (s *objectServer) write(body string) {
	s.version++
	s.body = body
}

// lines returns the file without the lines an own write may always change.
func (s *objectServer) lines() []string {
	var out []string
	for line := range strings.Lines(strings.ReplaceAll(s.body, "\r\n", "\n")) {
		if !strings.HasPrefix(line, "DTSTAMP") {
			out = append(out, strings.TrimSpace(line))
		}
	}
	return out
}

// events returns the events of a file as the app holds them after a sync.
func events(t *testing.T, file string) []cal.Event {
	doc, err := ical.NewDecoder(strings.NewReader(file)).Decode()
	require.NoError(t, err)
	return eventsFromObject(cal.Calendar{}, caldav.CalendarObject{Path: "/s.ics", Data: doc})
}

func stored(t *testing.T, file, uid string) *cal.Event {
	for _, ev := range events(t, file) {
		if ev.UID == uid {
			before := ev
			ev.Before = &before
			return &ev
		}
	}
	t.Fatal("no event " + uid)
	return nil
}

const movedUID = "s/20260327T100000"

func TestChangingASeriesKeepsTheRestOfTheFile(t *testing.T) {
	replace := func(pairs ...string) string { return strings.NewReplacer(pairs...).Replace(seriesFile) }
	for name, tc := range map[string]struct {
		uid    string
		change func(ev *cal.Event)
		want   string
	}{
		"another day deleted": {"s", func(ev *cal.Event) {
			ev.Recurrence = &cal.Recurrence{RRule: ev.Recurrence.RRule, ExDate: append([]string{"20260328T090000Z"}, ev.Recurrence.ExDate...)}
		}, replace("EXDATE;TZID=Europe/Berlin:20260326T100000", "EXDATE;TZID=Europe/Berlin:20260326T100000\nEXDATE;TZID=Europe/Berlin:20260328T100000")},
		"series renamed":    {"s", func(ev *cal.Event) { ev.Summary = "New" }, replace("SUMMARY:Daily", "SUMMARY:New")},
		"moved day renamed": {movedUID, func(ev *cal.Event) { ev.Summary = "New" }, replace("SUMMARY:Moved", "SUMMARY:New")},
		"series moved by a day and an hour": {"s", func(ev *cal.Event) { ev.Start, ev.End = ev.Start.Add(25*time.Hour), ev.End.Add(25*time.Hour) }, replace(
			"DTSTART;TZID=Europe/Berlin:20260325T100000", "DTSTART;TZID=Europe/Berlin:20260326T110000",
			"EXDATE;TZID=Europe/Berlin:20260326T100000", "EXDATE;TZID=Europe/Berlin:20260327T110000",
			"RECURRENCE-ID;TZID=Europe/Berlin:20260327T100000", "RECURRENCE-ID;TZID=Europe/Berlin:20260328T110000",
			"RECURRENCE-ID;TZID=Europe/Berlin:20260331T100000", "RECURRENCE-ID;TZID=Europe/Berlin:20260401T110000")},
	} {
		t.Run(name, func(t *testing.T) {
			s, p := newObjectServer(t, seriesFile)
			ev := stored(t, seriesFile, tc.uid)
			tc.change(ev)
			_, err := p.UpdateEvent(t.Context(), cal.Calendar{}, ev)
			require.NoError(t, err)
			require.ElementsMatch(t, (&objectServer{body: tc.want}).lines(), s.lines())
		})
	}
}

func TestDeletingAMovedDayKeepsTheSeries(t *testing.T) {
	s, p := newObjectServer(t, seriesFile)
	require.NoError(t, p.DeleteEvent(t.Context(), cal.Calendar{}, *stored(t, seriesFile, movedUID)))
	want := strings.Replace(seriesHead+seriesMaster+cancelledDay+"END:VCALENDAR\n", "SUMMARY:Daily", "EXDATE;TZID=Europe/Berlin:20260327T100000\nSUMMARY:Daily", 1)
	require.ElementsMatch(t, (&objectServer{body: want}).lines(), s.lines())
}

func TestChangeKeepsWhatAnotherClientWrote(t *testing.T) {
	s, p := newObjectServer(t, seriesFile)
	s.write(strings.Replace(s.body, "X-ROOM:red", "X-ROOM:green", 1)) // since the last sync
	s.afterGet = func() {
		s.afterGet = nil
		s.write(strings.Replace(s.body, "SUMMARY:Moved", "SUMMARY:Moved again", 1))
	}
	ev := stored(t, seriesFile, "s")
	ev.Summary = "New"
	_, err := p.UpdateEvent(t.Context(), cal.Calendar{}, ev)
	require.NoError(t, err)
	require.Subset(t, s.lines(), []string{"SUMMARY:New", "SUMMARY:Moved again", "X-ROOM:green"})

	s.afterGet = func() { s.write(s.body) }
	ev.Summary = "Never"
	_, err = p.UpdateEvent(t.Context(), cal.Calendar{}, ev)
	require.ErrorIs(t, err, errChanged)
	require.NotContains(t, s.body, "Never")
}
