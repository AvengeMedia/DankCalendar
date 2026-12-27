package caldav

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	cal "github.com/duxlabs-dev/dux-calendar/core/internal/calendar"
)

const multiGetBatch = 50

// listedObject is an object as the server lists it. etag is in the form it is
// stored in, empty if there is none to rely on.
type listedObject struct {
	href string
	etag string
}

func (o listedObject) key() string { return pathKey(o.href) }

// pathKey makes hrefs comparable that a server encodes in different ways.
func pathKey(href string) string {
	if u, err := url.Parse(href); err == nil {
		return u.Path
	}
	return href
}

// storedETag is the form of an ETag that Sync stores. The quotes mark an object
// that was read from the server by this code: an ETag stored after an own PUT,
// or by an earlier version, has none and never matches. The server may have
// changed what was PUT, and the earlier version kept details that were removed.
// Behind the quotes withRows adds how many rows the object has.
func storedETag(etag string) string {
	etag = strings.Trim(strings.TrimPrefix(unquoteETag(etag), "W/"), `"`)
	if etag == "" {
		return ""
	}
	return `"` + etag + `"`
}

// withRows adds the number of rows to a storedETag. An object can be stored in
// part, when a sync is cut off or another file has one of its events too.
func withRows(etag string, rows int) string {
	if etag == "" {
		return ""
	}
	return etag + " " + strconv.Itoa(rows)
}

// rowsOf counts the rows an object is stored in: one for each UID.
func rowsOf(events []cal.Event, tasks []cal.Task) int {
	eventUIDs, taskUIDs := map[string]struct{}{}, map[string]struct{}{}
	for _, ev := range events {
		eventUIDs[ev.UID] = struct{}{}
	}
	for _, t := range tasks {
		taskUIDs[t.UID] = struct{}{}
	}
	return len(eventUIDs) + len(taskUIDs)
}

// storedObject is what is stored of an object, which can hold several events.
// etag is empty if that isn't all of it.
type storedObject struct {
	uids []string
	etag string
}

func storedObjects(items []cal.StoredItem) map[string]*storedObject {
	out := make(map[string]*storedObject, len(items))
	for _, item := range items {
		key := pathKey(item.RemoteID)
		obj, ok := out[key]
		if !ok {
			obj = &storedObject{etag: item.Etag}
			out[key] = obj
		}
		if obj.etag != item.Etag {
			obj.etag = ""
		}
		obj.uids = append(obj.uids, item.UID)
	}
	for _, obj := range out {
		etag, complete := strings.CutSuffix(obj.etag, " "+strconv.Itoa(len(obj.uids)))
		if !complete {
			etag = ""
		}
		obj.etag = etag
	}
	return out
}

// fetchRun is a sync between its pages. Each batch of objects is a page, so
// that what was fetched is stored even if the rest is cut off.
type fetchRun struct {
	calendar string
	token    string
	want     []listedObject
	stored   map[string]*storedObject
	kept     []string
	// unchanged tells for a UID which unchanged object it is stored from.
	unchanged map[string]string

	arrived  int
	complete bool
	refused  []error
}

// Sync fetches the objects whose ETag isn't the stored one.
func (p *Provider) Sync(ctx context.Context, c cal.Calendar, cursor cal.SyncCursor) (*cal.SyncResult, error) {
	if p.run == nil || p.run.calendar != c.RemoteID {
		var items []cal.StoredItem
		if cursor.Stored != nil {
			var err error
			if items, err = cursor.Stored(ctx); err != nil {
				return nil, err
			}
		}
		token := calendarToken(p.calendarTag(ctx, c.RemoteID))
		if token != "" && token == cursor.Token && !writtenHere(items) {
			return &cal.SyncResult{Cursor: cal.SyncCursor{CalendarID: cursor.CalendarID, Token: token}}, nil
		}
		run, err := p.startRun(ctx, c, items)
		if err != nil {
			return nil, fmt.Errorf("list caldav objects %q: %w", c.RemoteID, err)
		}
		run.token = token
		p.run = run
	}

	result, err := p.nextPage(ctx, c, p.run)
	if err != nil || !result.More {
		p.run = nil
	}
	if err != nil {
		return nil, fmt.Errorf("fetch caldav objects %q: %w", c.RemoteID, err)
	}
	result.Cursor.CalendarID = cursor.CalendarID
	return result, nil
}

// calendarToken makes the ctag good for a day. It can come back although the
// calendar is another one: sabre/dav counts from 1 again in a new calendar of
// the same name, and a restored backup has the old count.
func calendarToken(ctag string) string {
	if ctag == "" {
		return ""
	}
	return time.Now().Format(time.DateOnly) + " " + ctag
}

// writtenHere tells whether the app wrote something since the last sync. Then
// an unchanged ctag means that another client undid it: Xandikos makes the ctag
// from the contents. An ETag without a number of rows is from a version that
// couldn't tell a part from the whole.
func writtenHere(items []cal.StoredItem) bool {
	return slices.ContainsFunc(items, func(item cal.StoredItem) bool {
		return !strings.HasPrefix(item.Etag, `"`) || strings.HasSuffix(item.Etag, `"`)
	})
}

func (p *Provider) startRun(ctx context.Context, c cal.Calendar, items []cal.StoredItem) (*fetchRun, error) {
	listed, err := p.listObjects(ctx, c.RemoteID)
	if err != nil {
		return nil, err
	}

	run := &fetchRun{calendar: c.RemoteID, stored: storedObjects(items), unchanged: map[string]string{}, complete: true}
	for _, obj := range listed {
		stored, ok := run.stored[obj.key()]
		if !ok || obj.etag == "" || stored.etag != obj.etag {
			run.want = append(run.want, obj)
			continue
		}
		run.kept = append(run.kept, stored.uids...)
		for _, uid := range stored.uids {
			run.unchanged[uid] = obj.key()
		}
	}
	return run, nil
}

func (p *Provider) nextPage(ctx context.Context, c cal.Calendar, run *fetchRun) (*cal.SyncResult, error) {
	batch := run.want[:min(len(run.want), multiGetBatch)]
	run.want = run.want[len(batch):]
	result := &cal.SyncResult{FullSnapshot: true, More: len(run.want) > 0, Kept: run.kept}
	run.arrived += len(run.kept)
	run.kept = nil

	if len(batch) > 0 {
		if err := p.fetchBatch(ctx, c, run, batch, result); err != nil {
			return nil, err
		}
	}
	if !result.More {
		if run.arrived == 0 && len(run.refused) > 0 {
			return nil, errors.Join(run.refused...)
		}
		if len(run.refused) > 0 {
			p.noticeItemsSkipped(c.RemoteID, errors.Join(run.refused...))
		}
		if run.complete {
			result.Cursor.Token = run.token
		}
	}
	return result, nil
}

func (p *Provider) fetchBatch(ctx context.Context, c cal.Calendar, run *fetchRun, batch []listedObject, result *cal.SyncResult) error {
	hrefs := make([]string, 0, len(batch))
	missing := make(map[string]listedObject, len(batch))
	for _, obj := range batch {
		hrefs = append(hrefs, obj.href)
		missing[obj.key()] = obj
	}
	objects, refused, err := p.multiGet(ctx, c.RemoteID, hrefs)
	if err != nil {
		return err
	}

	for _, obj := range objects {
		key := pathKey(obj.Path)
		etag := storedETag(obj.ETag)
		listed, asked := missing[key]
		switch {
		case asked && listed.etag == "":
			etag = ""
		case etag == "":
			etag = listed.etag
		case etag != listed.etag:
			// Changed since it was listed, so the ctag is older than this.
			run.complete = false
		}
		delete(missing, key)
		run.arrived++
		var events []cal.Event
		if c.HoldsEvents() {
			events = eventsFromObject(c, obj)
		}
		var tasks []cal.Task
		if c.HoldsTasks() {
			tasks = tasksFromObject(c, obj)
		}
		etag = withRows(etag, rowsOf(events, tasks))
		for _, ev := range events {
			if from, ok := run.unchanged[ev.UID]; ok && from != key {
				continue
			}
			ev.Etag = etag
			result.Changes = append(result.Changes, cal.EventChange{Type: cal.ChangeUpsert, Event: &ev})
		}
		for _, t := range tasks {
			t.Etag = etag
			if p.noticeUpgradedReminders(t) {
				// The notice comes from reading it, so read it every time.
				t.Etag = ""
				run.complete = false
			}
			result.TaskChanges = append(result.TaskChanges, cal.TaskChange{Type: cal.ChangeUpsert, Task: &t})
		}
	}

	var gone []error
	for _, r := range refused {
		run.refused = append(run.refused, r.err)
		if r.code != http.StatusNotFound && r.code != http.StatusGone {
			continue
		}
		if _, ok := run.stored[pathKey(r.href)]; ok {
			gone = append(gone, r.err)
		}
		delete(missing, pathKey(r.href))
	}
	// One listed object can be gone by now, but not all at once.
	if len(objects) == 0 && len(gone) > 1 {
		return errors.Join(gone...)
	}
	// Listed, but not sent: what is stored of them stays, and is asked for again.
	for key := range missing {
		if stored, ok := run.stored[key]; ok {
			result.Kept = append(result.Kept, stored.uids...)
		}
	}
	if len(refused)+len(missing) > 0 {
		run.complete = false
	}
	return nil
}

const calendarTagBody = `<?xml version="1.0" encoding="UTF-8"?>
<d:propfind xmlns:d="DAV:" xmlns:cs="http://calendarserver.org/ns/"><d:prop><cs:getctag/><d:sync-token/></d:prop></d:propfind>`

// calendarTag returns a mark that changes with every change in the calendar, or
// nothing if the server has none.
func (p *Provider) calendarTag(ctx context.Context, calendarPath string) string {
	var ms struct {
		Props []struct {
			CTag      string `xml:"http://calendarserver.org/ns/ getctag"`
			SyncToken string `xml:"DAV: sync-token"`
		} `xml:"DAV: response>propstat>prop"`
	}
	if err := p.propfind(ctx, calendarPath, "0", calendarTagBody, &ms); err != nil {
		return ""
	}
	for _, prop := range ms.Props {
		if tag := strings.TrimSpace(prop.CTag); tag != "" {
			return "ctag " + tag
		}
	}
	for _, prop := range ms.Props {
		if tag := strings.TrimSpace(prop.SyncToken); tag != "" {
			return "sync-token " + tag
		}
	}
	return ""
}

// Raw PROPFIND: go-webdav's higher-level helpers error on iCloud's 404
// propstats for props we don't even need. Hrefs stay in the server's own
// encoding, see objects.go.
const listObjectsBody = `<?xml version="1.0" encoding="UTF-8"?>
<d:propfind xmlns:d="DAV:"><d:prop><d:getetag/></d:prop></d:propfind>`

type listResponse struct {
	Href      string `xml:"DAV: href"`
	Status    string `xml:"DAV: status"`
	PropStats []struct {
		Status string `xml:"DAV: status"`
		ETag   string `xml:"DAV: prop>getetag"`
	} `xml:"DAV: propstat"`
}

// failure returns the status the collection itself was answered with, if that
// means that the list is not all there is. Not having an ETag is no failure.
func (r listResponse) failure() string {
	if code := statusCode(r.Status); code != 0 && code/100 != 2 {
		return r.Status
	}
	for _, ps := range r.PropStats {
		if statusCode(ps.Status) >= http.StatusInternalServerError {
			return ps.Status
		}
	}
	return ""
}

// listObjects fails if the answer may not be a whole list: what isn't in it
// gets deleted.
func (p *Provider) listObjects(ctx context.Context, calendarPath string) ([]listedObject, error) {
	var ms struct {
		XMLName   xml.Name       `xml:"DAV: multistatus"`
		Responses []listResponse `xml:"DAV: response"`
	}
	if err := p.propfind(ctx, calendarPath, "1", listObjectsBody, &ms); err != nil {
		return nil, err
	}

	normalizedCal := strings.TrimSuffix(calendarPath, "/")
	objects := make([]listedObject, 0, len(ms.Responses))
	etags := map[string]struct{}{}
	for _, r := range ms.Responses {
		u, err := url.Parse(strings.TrimSpace(r.Href))
		if err != nil || u.Path == "" {
			return nil, fmt.Errorf("unusable href %q in the list", r.Href)
		}
		if strings.TrimSuffix(u.Path, "/") == normalizedCal {
			if status := r.failure(); status != "" {
				return nil, fmt.Errorf("propfind %q: %s", calendarPath, status)
			}
			continue
		}
		if code := statusCode(r.Status); strings.HasSuffix(u.Path, "/") || code == http.StatusNotFound || code == http.StatusGone {
			continue
		}
		// With another status it is there all the same, only without an ETag.
		obj := listedObject{href: u.EscapedPath()}
		for _, ps := range r.PropStats {
			obj.etag = storedETag(ps.ETag)
			if obj.etag != "" {
				break
			}
		}
		etags[obj.etag] = struct{}{}
		objects = append(objects, obj)
	}
	// The same ETag for everything says nothing about any of them.
	if len(objects) > 1 && len(etags) == 1 {
		for i := range objects {
			objects[i].etag = ""
		}
	}
	return objects, nil
}

func (p *Provider) propfind(ctx context.Context, path, depth, body string, out any) error {
	target := p.endpoint.ResolveReference(&url.URL{Path: path})
	req, err := http.NewRequestWithContext(ctx, "PROPFIND", target.String(), strings.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Depth", depth)
	req.Header.Set("Content-Type", "text/xml; charset=utf-8")

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMultiStatus {
		return fmt.Errorf("propfind %q: %s", path, resp.Status)
	}
	if err := xml.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("decode propfind response: %w", err)
	}
	return nil
}

func (p *Provider) listObjectPaths(ctx context.Context, calendarPath string) ([]string, error) {
	objects, err := p.listObjects(ctx, calendarPath)
	paths := make([]string, 0, len(objects))
	for _, obj := range objects {
		paths = append(paths, obj.href)
	}
	return slices.Clip(paths), err
}
