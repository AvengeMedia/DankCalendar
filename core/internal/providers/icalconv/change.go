package icalconv

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	ical "github.com/emersion/go-ical"

	cal "github.com/duxlabs-dev/dux-calendar/core/internal/calendar"
	"github.com/duxlabs-dev/dux-calendar/core/internal/recurrence"
)

// SeriesUID is the UID an event has in its file. A changed day of a series is
// stored as "<uid>/<recurrence-id>", see EventFromComponent.
func SeriesUID(ev *cal.Event) string {
	if ev.RecurringID != "" {
		return ev.RecurringID
	}
	return ev.UID
}

// ApplyChange writes into doc what differs between ev.Before and ev. Everything
// else stays: other days of the series, properties the app doesn't know, and
// what another client changed in the meantime.
func ApplyChange(doc *ical.Calendar, ev *cal.Event, calTZ string) error {
	tz := NewTZResolver(doc, calTZ)
	comp, err := findEvent(doc, ev, tz)
	if err != nil {
		return err
	}
	current, _ := EventFromComponent("", comp, tz)
	before := ev.Before
	if before == nil {
		before = &current
	}

	was, now := BuildEvent(before, SeriesUID(ev)), BuildEvent(ev, SeriesUID(ev))
	same := func(name string) bool { return reflect.DeepEqual(was.Props[name], now.Props[name]) }
	for _, name := range []string{
		ical.PropSummary, ical.PropDescription, ical.PropLocation, ical.PropURL, "X-GOOGLE-CONFERENCE",
		ical.PropStatus, ical.PropTransparency, ical.PropRecurrenceRule, ical.PropAttendee, ical.PropOrganizer,
	} {
		switch {
		case same(name):
			continue
		case len(now.Props[name]) == 0:
			comp.Props.Del(name)
		default:
			comp.Props[name] = now.Props[name]
		}
		comp.Props.Del(richForms[name])
	}

	if err := changeTimes(doc, comp, before, current, ev, tz); err != nil {
		return err
	}

	switch {
	case repeats(ev):
		known := exDates(before)
		for _, value := range exDates(ev) {
			if slices.Contains(known, value) {
				continue
			}
			day, _, _, ok := parseDateTime(&ical.Prop{Name: ical.PropExceptionDates, Value: value}, tz)
			if !ok {
				return fmt.Errorf("unusable date %q", value)
			}
			exclude(comp, day, tz)
			// Another client may have changed this day by now.
			doc.Children = slices.DeleteFunc(doc.Children, func(child *ical.Component) bool { return isDayOf(child, ev.UID) && replaces(child, day, tz) })
		}
	case repeats(before):
		comp.Props.Del(ical.PropExceptionDates)
		doc.Children = slices.DeleteFunc(doc.Children, func(child *ical.Component) bool { return isDayOf(child, ev.UID) })
	}

	changeReminders(comp, before.Reminders, ev.Reminders, now.Children)
	stamp(comp)
	return nil
}

// richForms are second versions of a text that other clients show instead.
var richForms = map[string]string{
	ical.PropDescription: "X-ALT-DESC",
	ical.PropLocation:    "X-APPLE-STRUCTURED-LOCATION",
}

// changeTimes keeps the zone and form the times are written in, and a start the
// user didn't change: another client may have moved it.
func changeTimes(doc *ical.Calendar, comp *ical.Component, before *cal.Event, current cal.Event, ev *cal.Event, tz *TZResolver) error {
	moved := !ev.Start.Equal(before.Start) || ev.AllDay != current.AllDay
	if !moved && ev.End.Equal(before.End) {
		return nil
	}
	if moved {
		if err := moveDays(doc, comp, current, ev, tz); err != nil {
			return err
		}
	}
	start := comp.Props.Get(ical.PropDateTimeStart)
	if start == nil || ev.AllDay != current.AllDay {
		setEventTimes(comp.Props, ev)
		comp.Props.Del(ical.PropDuration)
		return nil
	}

	from, length := current.Start, ev.End.Sub(ev.Start)
	if moved {
		from = ev.Start
		start.Value = tz.inForm(start, from)
	}
	if ev.AllDay && length <= 0 {
		length = 24 * time.Hour
	}
	if comp.Props.Get(ical.PropDuration) != nil && length == current.End.Sub(current.Start) {
		return nil
	}
	end := comp.Props.Get(ical.PropDateTimeEnd)
	if end == nil {
		like := *start
		end = &like
		end.Name = ical.PropDateTimeEnd
	}
	end.Value = tz.inForm(end, from.Add(max(length, 0)))
	comp.Props.Set(end)
	comp.Props.Del(ical.PropDuration)
	return nil
}

// RemoveDay takes a changed day out of its series and excludes its date, which
// would come back otherwise.
func RemoveDay(doc *ical.Calendar, ev *cal.Event, calTZ string) error {
	tz := NewTZResolver(doc, calTZ)
	day, err := findEvent(doc, ev, tz)
	if err != nil {
		return err
	}
	doc.Children = slices.DeleteFunc(doc.Children, func(child *ical.Component) bool { return child == day })

	if series, err := findEvent(doc, &cal.Event{UID: SeriesUID(ev)}, tz); err == nil {
		exclude(series, ev.OriginalStart, tz)
		stamp(series)
	}
	return nil
}

// IsEmpty tells whether doc holds nothing but time zones.
func IsEmpty(doc *ical.Calendar) bool {
	return !slices.ContainsFunc(doc.Children, func(child *ical.Component) bool { return child.Name != ical.CompTimezone })
}

// exclude adds day to the excluded dates, in the form of the start.
func exclude(series *ical.Component, day time.Time, tz *TZResolver) {
	for _, t := range dates(series.Props[ical.PropExceptionDates], tz) {
		if t.Equal(day) {
			return
		}
	}
	prop := ical.NewProp(ical.PropExceptionDates)
	if start := series.Props.Get(ical.PropDateTimeStart); start != nil {
		if tzid := start.Params.Get(ical.ParamTimezoneID); tzid != "" {
			prop.Params.Set(ical.ParamTimezoneID, tzid)
		}
		prop.Value = tz.inForm(start, day)
	} else {
		prop.Value = day.UTC().Format("20060102T150405Z")
	}
	markDate(prop)
	series.Props.Add(prop)
}

// findEvent compares moments: another client may write the same one otherwise.
func findEvent(doc *ical.Calendar, ev *cal.Event, tz *TZResolver) (*ical.Component, error) {
	for _, child := range doc.Children {
		if child.Name != ical.CompEvent || ComponentUID(child) != SeriesUID(ev) {
			continue
		}
		isDay := child.Props.Get(ical.PropRecurrenceID) != nil
		if isDay == (ev.RecurringID != "") && (!isDay || replaces(child, ev.OriginalStart, tz)) {
			return child, nil
		}
	}
	return nil, errors.New("event not found, it may have changed since the last sync")
}

// replaces tells whether comp is the changed version of the day.
func replaces(comp *ical.Component, day time.Time, tz *TZResolver) bool {
	t, _, _, ok := parseDateTime(comp.Props.Get(ical.PropRecurrenceID), tz)
	return ok && t.Equal(day)
}

func isDayOf(comp *ical.Component, uid string) bool {
	return comp.Name == ical.CompEvent && ComponentUID(comp) == uid && comp.Props.Get(ical.PropRecurrenceID) != nil
}

func repeats(ev *cal.Event) bool {
	return ev.Recurrence != nil && len(ev.Recurrence.RRule)+len(ev.Recurrence.RDate) > 0
}

func exDates(ev *cal.Event) []string {
	if ev.Recurrence == nil {
		return nil
	}
	return ev.Recurrence.ExDate
}

// moveDays keeps the changed and deleted days of a series attached to it when
// its start moves: they name the date they replace.
func moveDays(doc *ical.Calendar, series *ical.Component, from cal.Event, to *cal.Event, tz *TZResolver) error {
	start := series.Props.Get(ical.PropDateTimeStart)
	if start == nil || !repeats(&from) || !repeats(to) || from.Start.Equal(to.Start) && from.AllDay == to.AllDay {
		return nil
	}
	days := slices.DeleteFunc(slices.Clone(doc.Children), func(child *ical.Component) bool { return !isDayOf(child, to.UID) })
	if from.AllDay != to.AllDay {
		if len(days)+len(series.Props[ical.PropExceptionDates])+len(series.Props[ical.PropRecurrenceDates]) > 0 {
			return errors.New("single days of this series were changed, added or deleted, so it can't be switched between all-day and timed")
		}
		return nil
	}

	// By the clock, so that it holds across a change to summer time.
	was := pattern{first: tz.clock(start, from.Start), rules: from.Recurrence.RRule}
	now := pattern{first: tz.clock(start, to.Start), rules: rawValues(series, ical.PropRecurrenceRule)}
	shift := now.first.Sub(was.first)
	sameRules := slices.Equal(was.rules, now.rules)
	if weeks := daysBetween(was.first, now.first)%7 == 0 && hasPart(now.rules, "FREQ=WEEKLY"); sameRules && !weeks && hasPart(now.rules, "BYDAY=", "BYMONTHDAY=", "BYYEARDAY=") {
		// The rule holds the days where they are.
		shift -= time.Duration(daysBetween(was.first, now.first)) * 24 * time.Hour
	}
	for _, t := range dates(series.Props[ical.PropRecurrenceDates], tz) {
		was.extra = append(was.extra, tz.clock(start, t))
		now.extra = append(now.extra, tz.clock(start, t).Add(shift))
	}

	fits := func(t time.Time, deleted bool) bool {
		old := tz.clock(start, t)
		moved := old.Add(shift)
		return !was.has(old) || now.has(moved) || deleted && moved.Before(now.first)
	}
	move := func(t time.Time) time.Time { return tz.at(start, tz.clock(start, t).Add(shift)) }
	unfit := errors.New("a changed or deleted day of this series would no longer be one of its days, so it can't be moved like this")
	for _, t := range dates(series.Props[ical.PropExceptionDates], tz) {
		if sameRules && !fits(t, true) {
			return unfit
		}
	}
	for _, day := range days {
		for _, t := range dates(day.Props[ical.PropRecurrenceID], tz) {
			if sameRules && !fits(t, false) {
				return unfit
			}
		}
	}

	moveDates(series.Props[ical.PropExceptionDates], tz, move)
	moveDates(series.Props[ical.PropRecurrenceDates], tz, move)
	for _, day := range days {
		moveDates(day.Props[ical.PropRecurrenceID], tz, move)
		stamp(day)
	}
	return nil
}

// pattern is the days of a series by the clock, whenever it ends.
type pattern struct {
	first time.Time
	rules []string
	extra []time.Time
}

func (p pattern) has(t time.Time) bool {
	var rules []string
	for _, rule := range p.rules {
		parts := slices.DeleteFunc(strings.Split(rule, ";"), func(part string) bool { return hasPart([]string{part}, "COUNT=", "UNTIL=") })
		rules = append(rules, strings.Join(parts, ";"))
	}
	found, _ := recurrence.Expand(recurrence.Series{Start: p.first, RRule: rules}, t, t)
	return len(found) > 0 || slices.ContainsFunc(p.extra, t.Equal)
}

func hasPart(rules []string, starts ...string) bool {
	for _, rule := range rules {
		for part := range strings.SplitSeq(strings.ToUpper(rule), ";") {
			if slices.ContainsFunc(starts, func(start string) bool { return strings.HasPrefix(part, start) }) {
				return true
			}
		}
	}
	return false
}

func daysBetween(a, b time.Time) int {
	const day = 24 * time.Hour
	return int(b.Truncate(day).Sub(a.Truncate(day)) / day)
}

// dates returns the moments in props, without those it can't read.
func dates(props []ical.Prop, tz *TZResolver) []time.Time {
	var out []time.Time
	eachDate(props, func(one *ical.Prop) {
		if t, _, _, ok := parseDateTime(one, tz); ok {
			out = append(out, t)
		}
	})
	return out
}

// moveDates changes date values and keeps the form each is written in.
func moveDates(props []ical.Prop, tz *TZResolver, move func(time.Time) time.Time) {
	eachDate(props, func(one *ical.Prop) {
		if t, _, _, ok := parseDateTime(one, tz); ok {
			one.Value = tz.inForm(one, move(t))
		}
	})
}

// eachDate hands out the values of props one by one and takes over the changes.
func eachDate(props []ical.Prop, do func(one *ical.Prop)) {
	for i := range props {
		values := strings.Split(props[i].Value, ",")
		for j, value := range values {
			one := props[i]
			one.Value = strings.TrimSpace(value)
			do(&one)
			values[j] = one.Value
		}
		props[i].Value = strings.Join(values, ",")
	}
}

// changeReminders leaves alarms alone that the app can't show, like emails.
func changeReminders(comp *ical.Component, before, after []cal.Reminder, alarms []*ical.Component) {
	comp.Children = slices.DeleteFunc(comp.Children, func(alarm *ical.Component) bool {
		one := remindersFromComponent(&ical.Component{Children: []*ical.Component{alarm}})
		return len(one) == 1 && slices.Contains(before, one[0]) && !slices.Contains(after, one[0])
	})
	for _, alarm := range alarms {
		one := remindersFromComponent(&ical.Component{Children: []*ical.Component{alarm}})
		if len(one) == 1 && !slices.Contains(before, one[0]) {
			comp.Children = append(comp.Children, alarm)
		}
	}
}

func stamp(comp *ical.Component) {
	now := time.Now().UTC()
	comp.Props.SetDateTime(ical.PropDateTimeStamp, now)
	if comp.Props.Get(ical.PropLastModified) != nil {
		comp.Props.SetDateTime(ical.PropLastModified, now)
	}
}
