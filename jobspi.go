package main

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

// Position is one role parsed from a LinkedIn profile's Experience section.
type Position struct {
	Title          string
	Company        string
	EmploymentType string
	Dates          string // e.g. "Aug 2015 - Present"
	TimeInRole     string // e.g. "11 yrs 4 mos"
	CompanyTenure  string // total time at the company across grouped roles
	Location       string
	Current        bool
}

// ---------------------------------------------------------------------------
// Experience JSON model
//
// The experience endpoint returns PagedListComponent entities in "included":
//   - the main list (entityUrn contains ",urn:li:fsd_profile:") with one entity
//     per company/role, in profile order (current roles first);
//   - one list per multi-role company (entityUrn contains
//     "urn:li:fsd_profilePositionGroup:"). The main list holds a group header
//     for it (title = company, subtitle = "Full-time · 2 yrs 8 mos") whose
//     subComponents reference the group list by URN.
//
// Single role:  titleV2=title, subtitle="Company · Full-time",
//               caption="Sep 2026 - Present · 3 mos", metadata=location
// Grouped role: titleV2=title, subtitle=employment type or empty,
//               caption=dates, metadata=location
// ---------------------------------------------------------------------------

type textVM struct {
	Text string `json:"text"`
}

type expEntity struct {
	TitleV2 *struct {
		Text *textVM `json:"text"`
	} `json:"titleV2"`
	Subtitle         *textVM `json:"subtitle"`
	Caption          *textVM `json:"caption"`
	Metadata         *textVM `json:"metadata"`
	TextActionTarget string  `json:"textActionTarget"`
	Image            *struct {
		AccessibilityText string `json:"accessibilityText"`
	} `json:"image"`
	SubComponents *struct {
		Components []struct {
			Components struct {
				PagedList string `json:"*pagedListComponent"`
			} `json:"components"`
		} `json:"components"`
	} `json:"subComponents"`
}

func (e *expEntity) title() string {
	if e.TitleV2 != nil && e.TitleV2.Text != nil {
		return strings.TrimSpace(e.TitleV2.Text.Text)
	}
	return ""
}

func vmText(v *textVM) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(v.Text)
}

func (e *expEntity) groupRef() string {
	if e.SubComponents == nil {
		return ""
	}
	for _, c := range e.SubComponents.Components {
		if strings.Contains(c.Components.PagedList, "fsd_profilePositionGroup") {
			return c.Components.PagedList
		}
	}
	return ""
}

type expResponse struct {
	Data struct {
		Errors []struct {
			Message    string `json:"message"`
			Extensions struct {
				Status int `json:"status"`
			} `json:"extensions"`
		} `json:"errors"`
	} `json:"data"`
	Included []struct {
		Type       string `json:"$type"`
		EntityUrn  string `json:"entityUrn"`
		Components *struct {
			Elements []struct {
				Components struct {
					EntityComponent *expEntity `json:"entityComponent"`
				} `json:"components"`
			} `json:"elements"`
		} `json:"components"`
	} `json:"included"`
}

// errProfileInaccessible means LinkedIn refused to show this profile to the
// account (out of network / privacy settings). Not a tool failure.
type errProfileInaccessible struct{ msg string }

func (e errProfileInaccessible) Error() string { return e.msg }

var employmentTypes = []string{
	"full-time", "part-time", "self-employed", "freelance", "contract", "internship",
	"apprenticeship", "seasonal", "temporary", "permanent", "volunteer",
}

func isEmploymentType(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	for _, t := range employmentTypes {
		if s == t {
			return true
		}
	}
	return false
}

// isTenure reports whether s looks like "2 yrs 8 mos" / "1 yr" / "7 mos".
func isTenure(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return false
	}
	if s == "less than a year" {
		return true
	}
	for _, f := range strings.Fields(s) {
		switch f {
		case "yr", "yrs", "mo", "mos":
			continue
		}
		if _, err := fmt.Sscanf(f, "%d", new(int)); err != nil {
			return false
		}
	}
	return true
}

func splitDots(s string) []string {
	var out []string
	for _, p := range strings.Split(s, "·") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// splitCaption turns "Aug 2015 - Present · 11 yrs 4 mos" into dates and
// time-in-role.
func splitCaption(caption string) (dates, timeInRole string) {
	parts := splitDots(caption)
	for _, p := range parts {
		if isTenure(p) {
			timeInRole = p
		} else if dates == "" {
			dates = p
		}
	}
	return
}

func logoCompany(e *expEntity) string {
	if e.Image == nil {
		return ""
	}
	t := strings.TrimSpace(e.Image.AccessibilityText)
	if strings.HasSuffix(t, " logo") {
		return strings.TrimSpace(strings.TrimSuffix(t, " logo"))
	}
	return ""
}

func parseExperience(body []byte) ([]Position, error) {
	var resp expResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("unparseable experience JSON: %w", err)
	}
	if len(resp.Data.Errors) > 0 {
		e := resp.Data.Errors[0]
		if e.Extensions.Status == 403 || strings.Contains(strings.ToLower(e.Message), "can't be accessed") {
			return nil, errProfileInaccessible{e.Message}
		}
		return nil, fmt.Errorf("experience API error: %s", e.Message)
	}

	var main []*expEntity
	groups := map[string][]*expEntity{}
	for _, inc := range resp.Included {
		if inc.Components == nil || !strings.HasPrefix(inc.EntityUrn, "urn:li:fsd_profilePagedListComponent:") {
			continue
		}
		var ents []*expEntity
		for _, el := range inc.Components.Elements {
			if el.Components.EntityComponent != nil {
				ents = append(ents, el.Components.EntityComponent)
			}
		}
		if strings.Contains(inc.EntityUrn, "urn:li:fsd_profilePositionGroup:") {
			groups[inc.EntityUrn] = ents
		} else {
			main = ents
		}
	}

	var positions []Position
	for _, e := range main {
		if ref := e.groupRef(); ref != "" {
			// Multi-role company: header carries company name, employment
			// type and total tenure; roles live in the referenced list.
			company := e.title()
			if company == "" {
				company = logoCompany(e)
			}
			var groupType, tenure string
			for _, p := range splitDots(vmText(e.Subtitle)) {
				if isEmploymentType(p) {
					groupType = p
				} else if isTenure(p) {
					tenure = p
				}
			}
			roles, ok := groups[ref]
			if !ok {
				logger.Debug("JobSpi: grouped roles for %q not included in response", company)
				continue
			}
			for _, r := range roles {
				dates, inRole := splitCaption(vmText(r.Caption))
				empType := groupType
				if st := vmText(r.Subtitle); isEmploymentType(st) {
					empType = st
				}
				positions = append(positions, Position{
					Title:          r.title(),
					Company:        company,
					EmploymentType: empType,
					Dates:          dates,
					TimeInRole:     inRole,
					CompanyTenure:  tenure,
					Location:       vmText(r.Metadata),
					Current:        strings.HasSuffix(dates, "Present"),
				})
			}
			continue
		}

		// Single role at a company.
		var company, empType string
		for i, p := range splitDots(vmText(e.Subtitle)) {
			switch {
			case isEmploymentType(p):
				empType = p
			case i == 0:
				company = p
			}
		}
		if company == "" {
			company = logoCompany(e)
		}
		dates, inRole := splitCaption(vmText(e.Caption))
		positions = append(positions, Position{
			Title:          e.title(),
			Company:        company,
			EmploymentType: empType,
			Dates:          dates,
			TimeInRole:     inRole,
			CompanyTenure:  inRole,
			Location:       vmText(e.Metadata),
			Current:        strings.HasSuffix(dates, "Present"),
		})
	}
	return positions, nil
}

func experienceURL(profileID string) string {
	return voyagerGraphQL + "includeWebMetadata=false&variables=(profileUrn:urn%3Ali%3Afsd_profile%3A" + profileID +
		",sectionType:experience,locale:en_US)&queryId=voyagerIdentityDashProfileComponents.7f5e16224b53da3d4b722ed8f8f5fbf8"
}

// ---------------------------------------------------------------------------
// Legacy positionGroups endpoint
//
// /voyager/api/identity/profiles/{id}/positionGroups returns structured
// positions (real start/end dates, company, title, location) and is metered
// separately from the experience endpoint, so it keeps working after the
// experience endpoint hits its Fuse limit. It does not include employment type.
// ---------------------------------------------------------------------------

func positionGroupsURL(profileID string) string {
	return "https://www.linkedin.com/voyager/api/identity/profiles/" + profileID + "/positionGroups"
}

type lgDate struct {
	Month int `json:"month"`
	Year  int `json:"year"`
}

type lgPeriod struct {
	StartDate *lgDate `json:"startDate"`
	EndDate   *lgDate `json:"endDate"`
}

type lgResponse struct {
	Data struct {
		Elements []string `json:"*elements"`
	} `json:"data"`
	Included []struct {
		Type            string    `json:"$type"`
		EntityUrn       string    `json:"entityUrn"`
		Name            string    `json:"name"`
		TimePeriod      *lgPeriod `json:"timePeriod"`
		Positions       []string  `json:"*positions"`
		Title           string    `json:"title"`
		CompanyName     string    `json:"companyName"`
		LocationName    string    `json:"locationName"`
		GeoLocationName string    `json:"geoLocationName"`
	} `json:"included"`
}

var monthAbbr = []string{"", "Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"}

func formatLGDate(d *lgDate) string {
	if d == nil || d.Year == 0 {
		return ""
	}
	if d.Month >= 1 && d.Month <= 12 {
		return fmt.Sprintf("%s %d", monthAbbr[d.Month], d.Year)
	}
	return fmt.Sprintf("%d", d.Year)
}

// spanText renders a date range length the way LinkedIn does ("2 yrs 8 mos"),
// counting both the start and end month. An open-ended range runs to now.
func spanText(p *lgPeriod, now time.Time) string {
	if p == nil || p.StartDate == nil || p.StartDate.Year == 0 {
		return ""
	}
	sy, sm := p.StartDate.Year, max(p.StartDate.Month, 1)
	ey, em := now.Year(), int(now.Month())
	if p.EndDate != nil && p.EndDate.Year != 0 {
		ey, em = p.EndDate.Year, max(p.EndDate.Month, 1)
	}
	months := (ey-sy)*12 + (em - sm) + 1
	if months < 1 {
		return ""
	}
	y, m := months/12, months%12
	var parts []string
	switch {
	case y == 1:
		parts = append(parts, "1 yr")
	case y > 1:
		parts = append(parts, fmt.Sprintf("%d yrs", y))
	}
	switch {
	case m == 1:
		parts = append(parts, "1 mo")
	case m > 1:
		parts = append(parts, fmt.Sprintf("%d mos", m))
	}
	return strings.Join(parts, " ")
}

func parsePositionGroups(body []byte) ([]Position, error) {
	var resp lgResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("unparseable positionGroups JSON: %w", err)
	}
	byUrn := make(map[string]int, len(resp.Included))
	for i, inc := range resp.Included {
		byUrn[inc.EntityUrn] = i
	}
	now := time.Now()
	var positions []Position
	for _, groupUrn := range resp.Data.Elements {
		gi, ok := byUrn[groupUrn]
		if !ok {
			continue
		}
		group := resp.Included[gi]
		tenure := spanText(group.TimePeriod, now)
		for _, posUrn := range group.Positions {
			pi, ok := byUrn[posUrn]
			if !ok {
				continue
			}
			p := resp.Included[pi]
			company := p.CompanyName
			if company == "" {
				company = group.Name
			}
			location := p.LocationName
			if location == "" {
				location = p.GeoLocationName
			}
			var dates string
			current := false
			if p.TimePeriod != nil && p.TimePeriod.StartDate != nil {
				end := formatLGDate(p.TimePeriod.EndDate)
				if end == "" {
					end = "Present"
					current = true
				}
				dates = formatLGDate(p.TimePeriod.StartDate) + " - " + end
			}
			positions = append(positions, Position{
				Title:         strings.TrimSpace(p.Title),
				Company:       strings.TrimSpace(company),
				Dates:         dates,
				TimeInRole:    spanText(p.TimePeriod, now),
				CompanyTenure: tenure,
				Location:      strings.TrimSpace(location),
				Current:       current,
			})
		}
	}
	return positions, nil
}

// ---------------------------------------------------------------------------
// Endpoint selection
// ---------------------------------------------------------------------------

type positionSource struct {
	name  string
	url   func(string) string
	parse func([]byte) ([]Position, error)
}

var positionSources = []positionSource{
	{"experience", experienceURL, parseExperience},
	{"positionGroups", positionGroupsURL, parsePositionGroups},
}

// positionFetcher uses the experience endpoint (it includes employment type)
// until LinkedIn fuse-limits it, then moves to positionGroups. A one-off
// failure on one endpoint is retried on the other for that profile.
type positionFetcher struct {
	active  int
	limited [2]bool
}

func (f *positionFetcher) reset() {
	f.active = 0
	f.limited = [2]bool{}
}

func (f *positionFetcher) fetch(emp linkedInEmployee) ([]Position, error) {
	var lastErr error
	tried := 0
	for idx := f.active; tried < len(positionSources); idx = (idx + 1) % len(positionSources) {
		if f.limited[idx] {
			tried++
			continue
		}
		tried++
		src := positionSources[idx]
		body, err := voyagerGet(src.url(emp.ProfileID))
		var positions []Position
		if err == nil {
			positions, err = src.parse(body)
		}
		switch err.(type) {
		case nil:
			return positions, nil
		case errProfileInaccessible, errSessionLost:
			return nil, err
		case errRateLimited:
			f.limited[idx] = true
			if next := (idx + 1) % len(positionSources); !f.limited[next] {
				logger.Info("JobSpi: LinkedIn limited the %s endpoint (%v); switching to %s", src.name, err, positionSources[next].name)
				f.active = next
			}
			lastErr = err
		default:
			logger.Debug("JobSpi: %s endpoint failed for %s: %v", src.name, emp.Name, err)
			lastErr = err
		}
	}
	allLimited := true
	for _, l := range f.limited {
		allLimited = allLimited && l
	}
	if allLimited {
		return nil, errRateLimited{"experience and positionGroups endpoints are both fuse limited"}
	}
	return nil, lastErr
}

// ---------------------------------------------------------------------------
// JobSpi run + CSV output
// ---------------------------------------------------------------------------

func jobSpiCSVPath(base string) string {
	if base == "" {
		return "jobspi_output.csv"
	}
	for _, ext := range []string{".csv", ".txt"} {
		base = strings.TrimSuffix(base, ext)
	}
	return base + "_jobspi.csv"
}

// jobSpi fetches each enumerated employee's experience and streams current
// positions to CSV as it goes, so an interrupted or throttled run keeps
// everything collected so far.
func jobSpi() (int, error) {
	employees, err := enumerateEmployees()
	if err != nil && len(employees) == 0 {
		return 0, err
	}
	if err != nil {
		logger.Error("Using partial employee list: %v", err)
	}
	if len(employees) == 0 {
		return 0, fmt.Errorf("no employee profiles to query")
	}

	csvPath := jobSpiCSVPath(outputfile)
	f, err := os.Create(csvPath)
	if err != nil {
		return 0, fmt.Errorf("creating %s: %w", csvPath, err)
	}
	defer f.Close()
	w := csv.NewWriter(f)
	w.Write([]string{"Full Name", "Job Title", "Current Company", "Total Duration at Company", "Employment Type", "Location", "Time in Role", "Dates", "Profile URL"})
	w.Flush()

	logger.Info("JobSpi pulling experience for %d profiles (writing to %s)", len(employees), csvPath)
	var withCurrent, inaccessible, noExperience, noCurrent, failed, rows int
	prog := startProgress("JobSpi", len(employees))
	delay := time.Duration(sleep) * time.Second / 2

	fetcher := &positionFetcher{}
	cooldowns := []time.Duration{5 * time.Minute, 10 * time.Minute}
	cooldownsUsed := 0

	for i := 0; i < len(employees); i++ {
		emp := employees[i]
		if i > 0 {
			politeSleep(delay)
		}
		positions, err := fetcher.fetch(emp)
		switch err.(type) {
		case nil:
		case errProfileInaccessible:
			inaccessible++
			prog.Set(i + 1)
			continue
		case errRateLimited:
			if cooldownsUsed < len(cooldowns) {
				wait := cooldowns[cooldownsUsed]
				cooldownsUsed++
				logger.Info("JobSpi: every position endpoint is limited (%v); cooling down %s before retrying (%d/%d)", err, wait, cooldownsUsed, len(cooldowns))
				time.Sleep(wait)
				fetcher.reset()
				i-- // retry this profile
				continue
			}
			prog.Done()
			logger.Error("JobSpi stopped after %d/%d profiles: %v (LinkedIn's per-account quota; resume later, the CSV has everything collected so far)", i, len(employees), err)
			logger.Info("JobSpi Results: %d with current positions, %d inaccessible, %d no experience, %d no current position, %d failed", withCurrent, inaccessible, noExperience, noCurrent, failed)
			return rows, err
		case errSessionLost:
			prog.Done()
			logger.Error("JobSpi stopped after %d/%d profiles: %v", i, len(employees), err)
			logger.Info("JobSpi Results: %d with current positions, %d inaccessible, %d no experience, %d no current position, %d failed", withCurrent, inaccessible, noExperience, noCurrent, failed)
			return rows, err
		default:
			failed++
			logger.Error("JobSpi: position lookup for %s failed: %v", emp.Name, err)
			prog.Set(i + 1)
			continue
		}

		if len(positions) == 0 {
			noExperience++
			prog.Set(i + 1)
			continue
		}
		current := 0
		profileURL := "https://www.linkedin.com/in/" + emp.ProfileID
		for _, p := range positions {
			if !p.Current {
				continue
			}
			current++
			w.Write([]string{emp.Name, p.Title, orNA(p.Company), orNA(p.CompanyTenure), orNA(p.EmploymentType), orNA(p.Location), orNA(p.TimeInRole), orNA(p.Dates), profileURL})
			rows++
		}
		w.Flush()
		if err := w.Error(); err != nil {
			prog.Done()
			return rows, fmt.Errorf("writing %s: %w", csvPath, err)
		}
		if current > 0 {
			withCurrent++
		} else {
			noCurrent++
		}
		prog.Set(i + 1)
	}
	prog.Done()

	logger.Info("JobSpi Results: %d with current positions, %d inaccessible (out of network), %d no experience listed, %d no current position, %d failed", withCurrent, inaccessible, noExperience, noCurrent, failed)
	logger.Info("JobSpi CSV output written to %s (%d rows)", csvPath, rows)
	return rows, nil
}

func orNA(s string) string {
	if strings.TrimSpace(s) == "" {
		return "N/A"
	}
	return s
}
