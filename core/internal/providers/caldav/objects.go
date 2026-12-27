package caldav

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	ical "github.com/emersion/go-ical"
	"github.com/emersion/go-webdav/caldav"

	"github.com/duxlabs-dev/dux-calendar/core/internal/providers/icalconv"
)

// Hrefs travel as served: RFC 3986 §2.2 keeps "@" and "%40" distinct, Stalwart (#141) matches raw names, go-webdav decodes them.

func escapedPath(href string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(href))
	if err != nil || u.Path == "" {
		return "", false
	}
	return u.EscapedPath(), true
}

func objectPath(calendarPath, uid string) string {
	collection := (&url.URL{Path: strings.TrimSuffix(calendarPath, "/") + "/"}).EscapedPath()
	return collection + url.PathEscape(uid) + ".ics"
}

func (p *Provider) objectURL(href string) (string, error) {
	ref, err := url.Parse(href)
	if err != nil {
		return "", err
	}
	return p.endpoint.ResolveReference(&url.URL{Path: ref.Path, RawPath: ref.RawPath}).String(), nil
}

// errChanged is a refused If-Match.
var errChanged = errors.New("changed on the server")

func (p *Provider) doObject(ctx context.Context, method, href string, body []byte, header map[string]string) (*http.Response, error) {
	target, err := p.objectURL(href)
	if err != nil {
		return nil, err
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, err
	}
	for name, value := range header {
		req.Header.Set(name, value)
	}

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 == 2 {
		return resp, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusPreconditionFailed {
		return nil, fmt.Errorf("%w: %w", errChanged, responseError(resp))
	}
	return nil, responseError(resp)
}

func responseError(resp *http.Response) error {
	detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	text := strings.TrimSpace(string(detail))
	if text == "" {
		return errors.New(resp.Status)
	}
	return fmt.Errorf("%s: %s", resp.Status, text)
}

// ifMatch is empty without an ETag.
func ifMatch(etag string) map[string]string {
	if etag == "" {
		return map[string]string{}
	}
	return map[string]string{"If-Match": `"` + etag + `"`}
}

// putObject writes over the version etag names, or over any if it is empty.
func (p *Provider) putObject(ctx context.Context, href string, doc *ical.Calendar, etag string) (string, error) {
	var body bytes.Buffer
	if err := ical.NewEncoder(&body).Encode(doc); err != nil {
		return "", err
	}
	header := ifMatch(etag)
	header["Content-Type"] = ical.MIMEType
	resp, err := p.doObject(ctx, http.MethodPut, href, body.Bytes(), header)
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	return unquoteETag(resp.Header.Get("ETag")), nil
}

// getObject returns the object and its ETag, which is empty if there is none to
// use in If-Match: a weak one never matches there.
func (p *Provider) getObject(ctx context.Context, href string) (*ical.Calendar, string, error) {
	// A proxy that compresses the answer makes the ETag weak.
	resp, err := p.doObject(ctx, http.MethodGet, href, nil, map[string]string{"Accept-Encoding": "identity"})
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	doc, err := ical.NewDecoder(resp.Body).Decode()
	etag := unquoteETag(resp.Header.Get("ETag"))
	if strings.HasPrefix(etag, "W/") {
		etag = ""
	}
	return doc, etag, err
}

// changeObject changes the object as it is on the server now, and starts again
// with the new version if another client was faster. If nothing is left in it,
// it gets deleted.
func (p *Provider) changeObject(ctx context.Context, href string, change func(*ical.Calendar) error) (string, error) {
	var err error
	for range 3 {
		doc, etag, getErr := p.getObject(ctx, href)
		if getErr != nil {
			return "", fmt.Errorf("get caldav object %q: %w", href, getErr)
		}
		if err := change(doc); err != nil {
			return "", err
		}
		stored := ""
		if icalconv.IsEmpty(doc) {
			err = p.deleteObject(ctx, href, etag)
		} else {
			stored, err = p.putObject(ctx, href, doc, etag)
		}
		if err == nil {
			return stored, nil
		}
		if !errors.Is(err, errChanged) {
			break
		}
	}
	return "", fmt.Errorf("write caldav object %q: %w", href, err)
}

// deleteObject deletes the version etag names, or any if it is empty.
func (p *Provider) deleteObject(ctx context.Context, href, etag string) error {
	resp, err := p.doObject(ctx, http.MethodDelete, href, nil, ifMatch(etag))
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

const multiGetHead = `<?xml version="1.0" encoding="UTF-8"?>
<c:calendar-multiget xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav"><d:prop><d:getetag/><c:calendar-data/></d:prop>`

func multiGetBody(hrefs []string) string {
	var b strings.Builder
	b.WriteString(multiGetHead)
	for _, href := range hrefs {
		b.WriteString("<d:href>")
		_ = xml.EscapeText(&b, []byte(href))
		b.WriteString("</d:href>")
	}
	b.WriteString("</c:calendar-multiget>")
	return b.String()
}

// refusedObject is one the server lists but doesn't send. code is the status of
// the object itself: a 404 for one of its properties doesn't mean it is gone.
type refusedObject struct {
	href string
	code int
	err  error
}

// multiGet returns the objects it could decode alongside the ones the server
// refused (iCloud answers 404 for stale invites, #108).
func (p *Provider) multiGet(ctx context.Context, calendarPath string, hrefs []string) ([]caldav.CalendarObject, []refusedObject, error) {
	target := p.endpoint.ResolveReference(&url.URL{Path: calendarPath})
	req, err := http.NewRequestWithContext(ctx, "REPORT", target.String(), strings.NewReader(multiGetBody(hrefs)))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Depth", "1")
	req.Header.Set("Content-Type", "text/xml; charset=utf-8")

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMultiStatus {
		return nil, nil, responseError(resp)
	}
	return decodeMultiGet(resp.Body)
}

type multiGetResponse struct {
	Href      string `xml:"DAV: href"`
	Status    string `xml:"DAV: status"`
	PropStats []struct {
		Status string `xml:"DAV: status"`
		Prop   struct {
			ETag string `xml:"DAV: getetag"`
			Data string `xml:"urn:ietf:params:xml:ns:caldav calendar-data"`
		} `xml:"DAV: prop"`
	} `xml:"DAV: propstat"`
}

func (r multiGetResponse) calendarData() (data, etag string, err error) {
	if r.Status != "" && statusCode(r.Status)/100 != 2 {
		return "", "", errors.New(strings.TrimSpace(r.Status))
	}
	for _, ps := range r.PropStats {
		if statusCode(ps.Status)/100 != 2 || ps.Prop.Data == "" {
			continue
		}
		return ps.Prop.Data, unquoteETag(ps.Prop.ETag), nil
	}
	return "", "", errors.New("404 Not Found: missing calendar-data")
}

func decodeMultiGet(body io.Reader) ([]caldav.CalendarObject, []refusedObject, error) {
	var ms struct {
		Responses []multiGetResponse `xml:"DAV: response"`
	}
	if err := xml.NewDecoder(body).Decode(&ms); err != nil {
		return nil, nil, fmt.Errorf("decode multiget response: %w", err)
	}

	var objects []caldav.CalendarObject
	var refused []refusedObject
	for _, r := range ms.Responses {
		href, ok := escapedPath(r.Href)
		if !ok {
			continue
		}
		data, etag, err := r.calendarData()
		if err != nil {
			refused = append(refused, refusedObject{href: href, code: statusCode(r.Status), err: fmt.Errorf("%s: %w", href, err)})
			continue
		}
		doc, err := ical.NewDecoder(strings.NewReader(data)).Decode()
		if err != nil {
			return nil, nil, fmt.Errorf("decode %s: %w", href, err)
		}
		objects = append(objects, caldav.CalendarObject{Path: href, ETag: etag, Data: doc})
	}
	return objects, refused, nil
}

func statusCode(status string) int {
	fields := strings.Fields(status)
	if len(fields) < 2 {
		return 0
	}
	code, _ := strconv.Atoi(fields[1])
	return code
}

func unquoteETag(etag string) string {
	trimmed := strings.TrimSpace(etag)
	if unquoted, err := strconv.Unquote(trimmed); err == nil {
		return unquoted
	}
	return trimmed
}
