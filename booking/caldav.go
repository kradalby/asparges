package booking

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
)

// Request only the fields used for booking dates. Keep each series together
// so the existing reader can apply moved and cancelled occurrences.
const calendarQuery = `<C:calendar-query xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">
  <D:prop><C:calendar-data><C:comp name="VCALENDAR"><C:comp name="VEVENT">
    <C:prop name="UID"/><C:prop name="DTSTART"/><C:prop name="DTEND"/>
    <C:prop name="DURATION"/><C:prop name="STATUS"/><C:prop name="RECURRENCE-ID"/>
    <C:prop name="RRULE"/><C:prop name="RDATE"/><C:prop name="EXDATE"/><C:prop name="EXRULE"/>
  </C:comp></C:comp></C:calendar-data></D:prop>
  <C:filter><C:comp-filter name="VCALENDAR"><C:comp-filter name="VEVENT"/></C:comp-filter></C:filter>
</C:calendar-query>`

type calDAVLogin struct {
	URL      string `json:"url"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// UseCalDAV reads the private collection URL and the reader's credentials together.
func (cfg *Config) UseCalDAV(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read CalDAV credential: %w", err)
	}
	var login calDAVLogin
	if err := json.Unmarshal(data, &login); err != nil {
		return errors.New("invalid CalDAV credential JSON")
	}
	u, err := url.Parse(login.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.Path == "" || strings.ContainsAny(login.URL, "?#") {
		return errors.New("CalDAV needs an HTTPS collection URL without credentials, query or fragment")
	}
	if login.Username == "" || strings.Contains(login.Username, ":") || login.Password == "" {
		return errors.New("CalDAV needs a username and password")
	}
	cfg.caldav = &login
	return nil
}

// An HTTP 207 can include failed reads. One missing event could show a
// booked day as free, so discard the entire result if any resource fails.
func calDAVCalendars(body []byte) ([]io.Reader, error) {
	var multi struct {
		XMLName   xml.Name `xml:"DAV: multistatus"`
		Responses []struct {
			Status string `xml:"DAV: status"`
			Stats  []struct {
				Status string `xml:"DAV: status"`
				Prop   struct {
					Data []string `xml:"urn:ietf:params:xml:ns:caldav calendar-data"`
				} `xml:"DAV: prop"`
			} `xml:"DAV: propstat"`
		} `xml:"DAV: response"`
	}
	if err := xml.Unmarshal(body, &multi); err != nil {
		return nil, fmt.Errorf("CalDAV response: %w", err)
	}
	var calendars []io.Reader
	for i, r := range multi.Responses {
		if r.Status != "" || len(r.Stats) != 1 {
			return nil, fmt.Errorf("CalDAV response %d incomplete", i+1)
		}
		stat := r.Stats[0]
		fields := strings.Fields(stat.Status)
		if len(fields) < 2 || fields[1] != "200" || len(stat.Prop.Data) != 1 {
			return nil, fmt.Errorf("CalDAV response %d missing calendar data", i+1)
		}
		calendars = append(calendars, strings.NewReader(stat.Prop.Data[0]))
	}
	return calendars, nil
}
