package site

import (
	"cmp"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Status is an event's lifecycle state. Only published events are public.
type Status string

const (
	Draft     Status = "draft"
	Published Status = "published"
)

// Event is one event page.
type Event struct {
	ID int64
	// Year and Slug form the address /arrangementer/{Year}/{Slug}. Until the
	// first publish they follow the start date and the title; from then on
	// they are frozen for good, so shared links keep working.
	Year int
	Slug string
	// SlugFromTitle is set while the slug is made from the title, and so
	// follows it until first publish; unset once someone chose the slug,
	// by typing it or by copying an event.
	SlugFromTitle bool
	Title         string
	// Summary is the short text in the list; BodyMD the full Markdown text.
	Summary   string
	BodyMD    string
	Start     Date
	StartTime string // HH:MM or ""
	// End is the last day of a run of consecutive days; zero means the event
	// ends on the day it starts.
	End     Date
	EndTime string // HH:MM or ""
	// ExtraDates are further separate days (a course), all after Start,
	// sorted. Each repeats StartTime and EndTime.
	ExtraDates  []Date
	PriceText   string
	TicketURL   string
	ShowInMenu  bool
	MenuLabel   string
	Status      Status
	Cancelled   bool
	PublishedAt time.Time // first publish; zero if never published
	CreatedAt   time.Time
	UpdatedAt   time.Time
	// Version counts the saves; a write names the one it was made from.
	Version     int64
	MainPhoto   *Photo
	ExtraPhotos []Photo
	// Poster is shown whole in the text and is the share image; nil for none.
	Poster *Photo
}

// Path is the event's address on the public site.
func (e Event) Path() string {
	return fmt.Sprintf("/arrangementer/%d/%s", e.Year, e.Slug)
}

// SlugFrozen reports whether the address can no longer change.
func (e Event) SlugFrozen() bool { return !e.PublishedAt.IsZero() }

// MaxRunDays bounds the days after Start, of a run to End and the extra
// dates: a market or a course lasts days or weeks, so a year is far beyond
// either.
const MaxRunDays = 366

// Revise applies the save rules to next, the edited version of prev (nil for
// a new event), and returns what is to be stored. Status and publish time only
// change through Publish and Unpublish. Until first publish the year follows
// the start date, and the slug the title (see Apply); after it, both are kept
// and an attempt to change the slug fails.
func Revise(prev *Event, next Event) (Event, error) {
	if prev != nil && prev.SlugFrozen() && next.Slug != "" && next.Slug != prev.Slug {
		return Event{}, fieldErr(FieldSlug, fmt.Errorf("%w: %q is published", ErrSlugFrozen, prev.Slug))
	}

	next = Apply(prev, next)

	if err := next.Validate(); err != nil {
		return Event{}, err
	}

	return next, nil
}

// Apply is Revise without the rules: the event as it would be stored. The
// admin previews drafts with it, which may break any rule while being typed.
//
// Before first publish the slug is made from the title, and follows it, while
// next has none. Any slug next has is one she chose, the title's own
// included, and stays until she empties it.
func Apply(prev *Event, next Event) Event {
	if prev == nil {
		next.Status, next.PublishedAt = Draft, time.Time{}
	} else {
		next.ID, next.Status, next.PublishedAt, next.CreatedAt = prev.ID, prev.Status, prev.PublishedAt, prev.CreatedAt
	}

	if next.SlugFrozen() {
		next.Slug, next.Year, next.SlugFromTitle = prev.Slug, prev.Year, prev.SlugFromTitle
	} else {
		next.SlugFromTitle = next.Slug == ""
		if next.SlugFromTitle {
			next.Slug = Slugify(next.Title)
			// A title that makes no address of its own ("Galleri", "2026")
			// makes none: the draft still saves, and publishing asks for one.
			if ValidateSlug(next.Slug) != nil {
				next.Slug = ""
			}
		}
		next.Year = next.Start.Year
	}

	next.ExtraDates = slices.SortedFunc(slices.Values(next.ExtraDates), Date.Compare)

	return next
}

// Validate checks the rules every stored event keeps, plus Publishable when
// the event is published, so an edit can never break a live page.
func (e Event) Validate() error {
	var errs []error

	if e.Slug != "" {
		errs = append(errs, fieldErr(FieldSlug, ValidateSlug(e.Slug)))
	}

	errs = append(errs, e.clockErr(FieldStartTime, e.StartTime), e.clockErr(FieldEndTime, e.EndTime))

	// The database keeps year 0 as no year at all, so a published one
	// would break the rule that it has one.
	if !e.Start.IsZero() && e.Start.Year == 0 {
		errs = append(errs, fieldErr(FieldStart, fmt.Errorf("%w: %s", ErrInvalidDate, e.Start)))
	}

	if !e.End.IsZero() && (e.Start.IsZero() || e.End.Before(e.Start)) {
		errs = append(errs, fieldErr(FieldEnd, ErrEndBeforeStart))
	}

	// Each day is a node of the page's structured data: a mistyped year must
	// not make that hundreds of thousands.
	if !e.Start.IsZero() && e.End.After(e.Start.AddDays(MaxRunDays)) {
		errs = append(errs, fieldErr(FieldEnd, fmt.Errorf("%w: %s to %s", ErrRunTooLong, e.Start, e.End)))
	}

	// The times are each day's hours, so a day cannot end before it starts,
	// however many days there are.
	if e.StartTime != "" && e.EndTime != "" && e.EndTime <= e.StartTime {
		errs = append(errs, fieldErr(FieldEndTime, fmt.Errorf("%w: %s-%s", ErrEndBeforeStart, e.StartTime, e.EndTime)))
	}

	for i, d := range e.ExtraDates {
		if e.Start.IsZero() || !d.After(e.Start) || d.After(e.Start.AddDays(MaxRunDays)) || (i > 0 && d == e.ExtraDates[i-1]) {
			errs = append(errs, fieldErr(FieldExtraDates, fmt.Errorf("%w: %s", ErrExtraDate, d)))
			break
		}
	}

	if e.TicketURL != "" && !validLink(e.TicketURL) {
		errs = append(errs, fieldErr(FieldTicketURL, fmt.Errorf("%w: %q", ErrTicketURL, e.TicketURL)))
	}

	seen := map[int64]bool{}
	photos := e.Photos()
	for i, p := range photos {
		// The second use of a photo is among the further photos, or the
		// poster, which comes last.
		if seen[p.ID] {
			f := FieldExtraPhotos
			if e.Poster != nil && i == len(photos)-1 {
				f = FieldPoster
			}
			errs = append(errs, &FieldError{Field: f, PhotoID: p.ID, Err: fmt.Errorf("%w: %d", ErrDuplicatePhoto, p.ID)})
		}
		seen[p.ID] = true
	}

	if e.Status == Published {
		errs = append(errs, e.Publishable())
	}

	return errors.Join(errs...)
}

// clockErr checks a start or end time, f: HH:MM, and a time Oslo has on
// every day of the event. One spring night the clocks skip an hour: a time
// in it would put the page's structured data at an hour that never comes.
func (e Event) clockErr(f Field, clock string) error {
	if clock == "" {
		return nil
	}

	if !ValidClock(clock) {
		return fieldErr(f, fmt.Errorf("%w: %q", ErrInvalidTime, clock))
	}

	if e.Start.IsZero() {
		return nil
	}

	for _, d := range e.Dates() {
		if _, ok := d.At(clock); !ok {
			return fieldErr(f, fmt.Errorf("%w: %s %s", ErrSkippedTime, d, clock))
		}
	}

	return nil
}

// validLink reports whether s is an absolute http or https address: links the
// pages put in an href must not run script or point nowhere.
func validLink(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != ""
}

// Publishable lists what is missing before the event can go public: a title,
// a start date, an address, and a main photo, with alt text on every photo.
// The photo is required because the list, the page banner and the share
// image are all built around it.
func (e Event) Publishable() error {
	var errs []error

	if strings.TrimSpace(e.Title) == "" {
		errs = append(errs, fieldErr(FieldTitle, ErrTitleRequired))
	}

	if e.Start.IsZero() {
		errs = append(errs, fieldErr(FieldStart, ErrStartRequired))
	}

	if e.Slug == "" {
		errs = append(errs, fieldErr(FieldSlug, ErrSlugRequired))
	}

	if e.MainPhoto == nil {
		errs = append(errs, fieldErr(FieldMainPhoto, ErrMainPhotoRequired))
	}

	for _, p := range e.Photos() {
		if strings.TrimSpace(p.Alt) == "" {
			errs = append(errs, e.photoErr(p.ID, ErrAltRequired))
		}
	}

	return errors.Join(errs...)
}

// Photos is every photo of the event in page order: main, extras, poster.
func (e Event) Photos() []Photo {
	var out []Photo
	if e.MainPhoto != nil {
		out = append(out, *e.MainPhoto)
	}

	out = append(out, e.ExtraPhotos...)
	if e.Poster != nil {
		out = append(out, *e.Poster)
	}

	return out
}

// Publish makes the event public. The first publish stamps PublishedAt,
// which freezes the address.
func (e Event) Publish(now time.Time) (Event, error) {
	e.Status = Published
	if e.PublishedAt.IsZero() {
		e.PublishedAt = now
	}

	if err := e.Validate(); err != nil {
		return Event{}, err
	}

	return e, nil
}

// Unpublish hides the event again. Its address stays frozen, so publishing it
// later brings back the same link.
func (e Event) Unpublish() Event {
	e.Status = Draft
	return e
}

// Copy is "Lag kopi": a new draft of a recurring event with the same text,
// photos and menu setting, and no dates, since those are what changes. The
// slug is kept, as one chosen, so a copied julemarked stays "julemarked"
// whatever its title becomes; it can be edited until the copy is published.
func (e Event) Copy() Event {
	c := e
	c.ID = 0
	c.Year = 0
	c.Start, c.End, c.ExtraDates = Date{}, Date{}, nil
	c.Status, c.Cancelled, c.SlugFromTitle = Draft, false, false
	c.PublishedAt, c.CreatedAt, c.UpdatedAt = time.Time{}, time.Time{}, time.Time{}
	if e.MainPhoto != nil {
		p := *e.MainPhoto
		c.MainPhoto = &p
	}
	c.ExtraPhotos = slices.Clone(e.ExtraPhotos)
	if e.Poster != nil {
		p := *e.Poster
		c.Poster = &p
	}

	return c
}

// days is every day the event starts on: Start and the extra dates, cut at
// MaxRunDays as Dates cuts a run, for a row stored before that rule.
func (e Event) days() []Date {
	limit := e.Start.AddDays(MaxRunDays)
	out := []Date{e.Start}

	for _, d := range e.ExtraDates {
		if !d.After(limit) {
			out = append(out, d)
		}
	}

	return out
}

// Dates is every day the event takes place, sorted: each day from Start to
// End, and the extra dates. StartTime and EndTime are the hours of each. A
// run is cut at MaxRunDays: a row stored before that rule may run for
// centuries, and a public page must not list them all.
func (e Event) Dates() []Date {
	out := e.days()

	for d, end := e.Start, e.end(); d.Before(end); {
		d = DateOf(time.Date(d.Year, d.Month, d.Day+1, 0, 0, 0, 0, time.UTC))
		out = append(out, d)
	}

	slices.SortFunc(out, Date.Compare)

	return slices.Compact(out)
}

// end is End cut at MaxRunDays, as days cuts the extra dates, so that the
// prose, the structured data and the day it is over agree.
func (e Event) end() Date {
	if limit := e.Start.AddDays(MaxRunDays); e.End.After(limit) {
		return limit
	}

	return e.End
}

// LastDay is the final day the event runs.
func (e Event) LastDay() Date {
	return slices.MaxFunc(append(e.days(), e.end()), Date.Compare)
}

// IsOver reports whether the event's last day has ended in Oslo. Until then,
// including during the last day, it counts as upcoming; so does a draft
// without a date, where its date will put it.
func (e Event) IsOver(now time.Time) bool {
	return !e.Start.IsZero() && Today(now).After(e.LastDay())
}

// NextDate is the day the event next starts: the first of its days that is
// today or later, or today while a multi-day run is in progress. It is zero
// once the event is over.
func (e Event) NextDate(now time.Time) Date {
	if e.IsOver(now) {
		return Date{}
	}

	// A run in progress comes before any extra date after it.
	today := Today(now)
	if !today.Before(e.Start) && !today.After(e.end()) {
		return today
	}

	for _, d := range slices.SortedFunc(slices.Values(e.days()), Date.Compare) {
		if !d.Before(today) {
			return d
		}
	}

	return today
}

// Split divides events into upcoming, soonest first by NextDate, and past,
// newest first by start date. An event stays upcoming until its last day is
// over.
func Split(events []Event, now time.Time) (upcoming, past []Event) {
	for _, e := range events {
		if e.IsOver(now) {
			past = append(past, e)
		} else {
			upcoming = append(upcoming, e)
		}
	}

	slices.SortStableFunc(upcoming, func(a, b Event) int {
		return cmp.Or(
			a.NextDate(now).Compare(b.NextDate(now)),
			a.Start.Compare(b.Start),
			cmp.Compare(a.ID, b.ID),
		)
	})
	slices.SortStableFunc(past, func(a, b Event) int {
		return cmp.Or(b.Start.Compare(a.Start), cmp.Compare(b.ID, a.ID))
	})

	return upcoming, past
}

// MenuEntry is a link in the site header.
type MenuEntry struct {
	Label string
	Path  string
}

// Menu is the header links contributed by events: each published event with
// ShowInMenu, labelled by MenuLabel or else its title, until it is over.
func Menu(events []Event, now time.Time) []MenuEntry {
	var shown []Event
	for _, e := range events {
		if e.Status == Published && e.ShowInMenu {
			shown = append(shown, e)
		}
	}

	upcoming, _ := Split(shown, now)

	entries := make([]MenuEntry, 0, len(upcoming))
	for _, e := range upcoming {
		label := strings.TrimSpace(e.MenuLabel)
		if label == "" {
			label = e.Title
		}
		entries = append(entries, MenuEntry{Label: label, Path: e.Path()})
	}

	return entries
}
