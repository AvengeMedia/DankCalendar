package caldav

import (
	"context"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/duxlabs-dev/dux-calendar/core/ent"
	"github.com/duxlabs-dev/dux-calendar/core/ent/account"
	cal "github.com/duxlabs-dev/dux-calendar/core/internal/calendar"
	"github.com/duxlabs-dev/dux-calendar/core/internal/mocks"
	"github.com/duxlabs-dev/dux-calendar/core/internal/sync"
	"github.com/duxlabs-dev/dux-calendar/core/repo"
)

// calendarServer is a CalDAV server with one calendar, and the backend that
// syncs it.
type calendarServer struct {
	t       *testing.T
	ics     map[string]string
	version map[string]int
	ctag    string
	refuse  map[string]string // status of an object, "silent" or "no data"
	listing string            // instead of the list

	fetched []string
	repo    *repo.Repo
	engine  *sync.Engine
	acc     *ent.Account
}

var hrefPattern = regexp.MustCompile(`/cal/([^<]+\.ics)`)

func newCalendarServer(t *testing.T) *calendarServer {
	s := &calendarServer{t: t, ics: map[string]string{}, version: map[string]int{}, refuse: map[string]string{}}
	server := httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(server.Close)

	client, err := repo.OpenMemory(t.Context())
	require.NoError(t, err)
	s.repo = repo.New(client)
	t.Cleanup(func() { _ = s.repo.Close() })
	s.acc, err = s.repo.CreateAccount(t.Context(), repo.CreateAccountInput{ID: "acc", Kind: account.KindCaldav, DisplayName: "Acc"})
	require.NoError(t, err)

	secrets := mocks.NewMockSecretStore(t)
	secrets.EXPECT().Get(mock.Anything, "acc", SecretKeyPassword).Return([]byte("pw"), nil)
	factory := mocks.NewMockProviderFactory(t)
	factory.EXPECT().Kind().Return(cal.AccountCalDAV)
	factory.EXPECT().Build(mock.Anything, mock.Anything, mock.Anything).RunAndReturn(func(ctx context.Context, acc cal.Account, _ cal.SecretStore) (cal.Provider, error) {
		return New(ctx, acc, secrets, server.URL, "user")
	})
	registry := cal.NewRegistry()
	registry.Register(factory)
	s.engine = sync.NewEngine(s.repo, registry, nil, 0)
	return s
}

func (s *calendarServer) etag(name string) string {
	return fmt.Sprintf(`"%s-%d"`, name, s.version[name])
}

func (s *calendarServer) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	answer := func(href, prop string) string {
		return `<d:response><d:href>` + href + `</d:href><d:propstat><d:prop>` + prop + `</d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`
	}
	var out strings.Builder
	switch {
	case r.Method == "REPORT":
		for _, m := range hrefPattern.FindAllStringSubmatch(string(body), -1) {
			name := m[1]
			s.fetched = append(s.fetched, name)
			switch status := s.refuse[name]; status {
			case "":
				out.WriteString(answer("/cal/"+name, `<d:getetag>`+html.EscapeString(s.etag(name))+`</d:getetag><c:calendar-data>`+html.EscapeString(s.ics[name])+`</c:calendar-data>`))
			case "silent":
			case "no data":
				out.WriteString(`<d:response><d:href>/cal/` + name + `</d:href><d:propstat><d:prop><c:calendar-data/></d:prop><d:status>HTTP/1.1 404 Not Found</d:status></d:propstat></d:response>`)
			default:
				out.WriteString(`<d:response><d:href>/cal/` + name + `</d:href><d:status>HTTP/1.1 ` + status + `</d:status></d:response>`)
			}
		}
	case strings.Contains(string(body), "getctag"):
		out.WriteString(answer("/cal/", `<cs:getctag>`+s.ctag+`</cs:getctag>`))
	case strings.Contains(string(body), "<d:getetag/>"):
		if s.listing != "" {
			writeMultiStatus(w, s.listing)
			return
		}
		for name := range s.ics {
			out.WriteString(answer("/cal/"+name, `<d:getetag>`+html.EscapeString(s.etag(name))+`</d:getetag>`))
		}
	default:
		out.WriteString(answer("/cal/", `<d:resourcetype><d:collection/><c:calendar/></d:resourcetype><d:displayname>Cal</d:displayname><d:current-user-principal><d:href>/</d:href></d:current-user-principal><c:calendar-home-set><d:href>/</d:href></c:calendar-home-set><c:supported-calendar-component-set><c:comp name="VEVENT"/></c:supported-calendar-component-set>`))
	}
	writeMultiStatus(w, `<?xml version="1.0"?><d:multistatus xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav" xmlns:cs="http://calendarserver.org/ns/">`+out.String()+`</d:multistatus>`)
}

func (s *calendarServer) put(name string, events ...string) {
	s.version[name]++
	s.ics[name] = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//x//x//EN\r\n" + strings.Join(events, "") + "END:VCALENDAR\r\n"
}

func vevent(uid, summary, more string) string {
	return "BEGIN:VEVENT\r\nUID:" + uid + "\r\nDTSTAMP:20260101T000000Z\r\nDTSTART:20260507T140000Z\r\nDTEND:20260507T150000Z\r\nSUMMARY:" + summary + "\r\n" + more + "END:VEVENT\r\n"
}

// sync returns what was fetched for it.
func (s *calendarServer) sync() []string {
	s.t.Helper()
	s.fetched = nil
	require.NoError(s.t, s.engine.SyncAccount(s.t.Context(), s.acc))
	slices.Sort(s.fetched)
	return s.fetched
}

func (s *calendarServer) rows() map[string]string {
	events, err := s.repo.Client().Event.Query().All(s.t.Context())
	require.NoError(s.t, err)
	out := map[string]string{}
	for _, ev := range events {
		out[ev.UID] = ev.Summary
	}
	return out
}

func TestSyncFetchesOnlyWhatChanged(t *testing.T) {
	s := newCalendarServer(t)
	exception := vevent("series", "moved", "RECURRENCE-ID:20260508T140000Z\r\n")
	s.put("a.ics", vevent("a", "A", ""))
	s.put("b.ics", vevent("b", "B", ""))
	s.put("series.ics", vevent("series", "daily", "RRULE:FREQ=DAILY\r\n"), exception)
	require.Len(t, s.sync(), 3)
	want := map[string]string{"a": "A", "b": "B", "series": "daily", "series/20260508T140000Z": "moved"}
	require.Equal(t, want, s.rows())
	require.Empty(t, s.sync())
	require.Equal(t, want, s.rows())

	s.put("a.ics", vevent("a", "A2", ""))
	s.put("c.ics", vevent("c", "C", ""))
	delete(s.ics, "b.ics")
	require.Equal(t, []string{"a.ics", "c.ics"}, s.sync())
	delete(want, "b")
	want["a"], want["c"] = "A2", "C"
	require.Equal(t, want, s.rows())

	s.put("series.ics", vevent("series", "daily", "RRULE:FREQ=DAILY\r\n"))
	require.Equal(t, []string{"series.ics"}, s.sync())
	delete(want, "series/20260508T140000Z")
	require.Equal(t, want, s.rows())
}

func TestSyncKeepsWhatIsLeftOutOfTheAnswer(t *testing.T) {
	for _, status := range []string{"silent", "no data", "503 Service Unavailable", "404 Not Found"} {
		t.Run(status, func(t *testing.T) {
			s := newCalendarServer(t)
			s.ctag = "1"
			s.put("a.ics", vevent("a", "A", ""))
			s.put("b.ics", vevent("b", "B", ""))
			s.sync()

			s.ctag = "2"
			s.put("a.ics", vevent("a", "A2", ""))
			s.refuse["a.ics"] = status
			require.Equal(t, []string{"a.ics"}, s.sync())
			want := map[string]string{"a": "A", "b": "B"}
			if strings.HasPrefix(status, "404") {
				delete(want, "a")
			}
			require.Equal(t, want, s.rows())

			delete(s.refuse, "a.ics")
			require.Equal(t, []string{"a.ics"}, s.sync(), "asked for again, though the calendar did not change")
			require.Equal(t, map[string]string{"a": "A2", "b": "B"}, s.rows())
		})
	}
}

func TestSyncTakesOnlyAWholeListForAList(t *testing.T) {
	const (
		head     = `<d:multistatus xmlns:d="DAV:">`
		a        = `<d:response><d:href>/cal/a.ics</d:href><d:propstat><d:prop><d:getetag>"a.ics-1"</d:getetag></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`
		noETag   = `<d:propstat><d:prop><d:getetag/></d:prop><d:status>HTTP/1.1 404 Not Found</d:status></d:propstat>`
		calendar = `<d:response><d:href>/cal/</d:href>`
		b        = `<d:response><d:href>/cal/b.ics</d:href>`
		status   = `<d:status>HTTP/1.1 507 Insufficient Storage</d:status>`
		end      = `</d:response>`
		tail     = `</d:multistatus>`
	)
	both, onlyA := map[string]string{"a": "A", "b": "B"}, map[string]string{"a": "A"}
	for name, tc := range map[string]struct {
		listing string
		want    map[string]string
	}{
		"the list is cut off":          {head + a + calendar + status + end + tail, both},
		"a web page":                   {`<html><body>Sign in</body></html>`, both},
		"an href that can't be read":   {head + a + `<d:response><d:href>/cal/%zz.ics</d:href>` + noETag + end + tail, both},
		"an object with an error":      {head + a + b + status + end + tail, both},
		"an object without an ETag":    {head + a + b + noETag + end + tail, both},
		"a calendar without an ETag":   {head + calendar + noETag + end + a + tail, onlyA},
		"nothing about the calendar":   {head + a + tail, onlyA},
		"an object that has just gone": {head + a + b + `<d:status>HTTP/1.1 404 Not Found</d:status>` + end + tail, onlyA},
	} {
		t.Run(name, func(t *testing.T) {
			s := newCalendarServer(t)
			s.put("a.ics", vevent("a", "A", ""))
			s.put("b.ics", vevent("b", "B", ""))
			s.sync()
			s.listing = tc.listing
			s.sync()
			require.Equal(t, tc.want, s.rows())
		})
	}
}
