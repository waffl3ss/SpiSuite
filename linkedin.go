package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type LinkedInSession struct {
	Client    *http.Client
	AjaxToken string
}

var linkedInBaseURL, _ = url.Parse("https://www.linkedin.com/")

// newLinkedInClient builds an HTTP client that uses the Chrome-fingerprinted
// transport (see transport.go) and a fresh cookie jar.
func newLinkedInClient() (*http.Client, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, fmt.Errorf("creating cookie jar: %w", err)
	}
	proxyURL, err := resolveProxy(proxyAddr)
	if err != nil {
		return nil, err
	}
	if proxyURL != nil {
		logger.Info("Routing LinkedIn traffic through proxy %s", proxyURL.Host)
	}
	return &http.Client{
		Jar:       jar,
		Transport: newBrowserTransport(proxyURL, time.Duration(timeout)*time.Second),
		Timeout:   time.Duration(timeout) * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("stopped after 10 redirects (last: %s)", req.URL)
			}
			return nil
		},
	}, nil
}

func linkedInCookie(jar http.CookieJar, name string) string {
	for _, c := range jar.Cookies(linkedInBaseURL) {
		if c.Name == name {
			return c.Value
		}
	}
	return ""
}

var htmlTitleRe = regexp.MustCompile(`(?is)<title>\s*(.*?)\s*</title>`)

func htmlTitle(body []byte) string {
	if m := htmlTitleRe.FindSubmatch(body); m != nil {
		return strings.TrimSpace(string(m[1]))
	}
	return ""
}

func isCloudflareChallenge(resp *http.Response, body []byte) bool {
	return resp.StatusCode == http.StatusForbidden && (strings.Contains(string(body), "_cf_chl_opt") || htmlTitle(body) == "Just a moment...")
}

var loginErrorRe = regexp.MustCompile(`(?s)id="error-for-(?:username|password)"[^>]*>\s*([^<]+?)\s*<`)

// errLoginFatal marks login failures where retrying would not help (bad
// credentials, blocked by Cloudflare, etc.).
type errLoginFatal struct{ msg string }

func (e errLoginFatal) Error() string { return e.msg }

// errLoginChallenge marks a LinkedIn security checkpoint.
type errLoginChallenge struct{ url string }

func (e errLoginChallenge) Error() string {
	return "LinkedIn presented a security checkpoint: " + e.url
}

// LinkedInLogin authenticates to LinkedIn. Order of preference:
//  1. -livelogin: user signs in via a real Firefox window, cookie captured
//  2. -cookie / YAML LinkedInCookie: reuse an existing li_at session
//  3. username/password form login
func LinkedInLogin() (*LinkedInSession, error) {
	if liveLogin {
		liAt, err := liveLoginCapture()
		if err != nil {
			return nil, fmt.Errorf("live browser login failed: %w", err)
		}
		logger.Info("To reuse this session without the browser, pass -cookie or set LinkedInCookie in YAML:")
		fmt.Printf("\n   li_at=%s\n\n", liAt)
		return linkedInCookieLogin(liAt)
	}
	if linkedin_cookie != "" {
		return linkedInCookieLogin(linkedin_cookie)
	}

	const maxTransientRetries = 3
	challenges, transient := 0, 0
	for {
		session, err := linkedInPasswordLogin()
		if err == nil {
			return session, nil
		}
		switch e := err.(type) {
		case errLoginFatal:
			return nil, e
		case errLoginChallenge:
			challenges++
			logger.Error("%v (attempt %d/%d)", e, challenges, linkedInRetryAmount)
			if challenges >= linkedInRetryAmount {
				return nil, fmt.Errorf("LinkedIn security checkpoint persisted after %d attempts. Log in once from a browser on this IP to clear it, or pass your li_at cookie with -cookie", challenges)
			}
			time.Sleep(5 * time.Second)
		default:
			transient++
			logger.Error("LinkedIn login attempt failed: %v (attempt %d/%d)", err, transient, maxTransientRetries)
			if transient >= maxTransientRetries {
				return nil, fmt.Errorf("LinkedIn login failed after %d attempts: %w", transient, err)
			}
			time.Sleep(3 * time.Second)
		}
	}
}

func linkedInPasswordLogin() (*LinkedInSession, error) {
	client, err := newLinkedInClient()
	if err != nil {
		return nil, errLoginFatal{err.Error()}
	}

	// Step 1: load the login page to obtain bcookie / JSESSIONID.
	loginPage := "https://www.linkedin.com/uas/login?trk=guest_homepage-basic_nav-header-signin"
	req, _ := http.NewRequest("GET", loginPage, nil)
	setBrowserNavHeaders(req)
	req.Header.Set("Sec-Fetch-Site", "none")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("loading login page: %w", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	logger.Debug("Login page: HTTP %d, %d bytes, title %q", resp.StatusCode, len(body), htmlTitle(body))

	if isCloudflareChallenge(resp, body) {
		return nil, errLoginFatal{"LinkedIn (Cloudflare) served a bot challenge on the login page (HTTP 403). The TLS fingerprint was rejected or this IP is flagged; try another egress IP, or use -cookie with a browser li_at cookie"}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("login page returned HTTP %d", resp.StatusCode)
	}

	bcookie := linkedInCookie(client.Jar, "bcookie")
	parts := strings.SplitN(bcookie, "&", 2)
	if len(parts) != 2 || strings.Trim(parts[1], "\"") == "" {
		return nil, fmt.Errorf("could not derive login CSRF token: bcookie missing or malformed (%q)", bcookie)
	}
	csrfParam := strings.Trim(parts[1], "\"")

	// Step 2: submit credentials.
	formData := url.Values{
		"session_key":      {linkedin_username},
		"session_password": {linkedin_password},
		"isJsEnabled":      {"false"},
		"loginCsrfParam":   {csrfParam},
	}
	req, _ = http.NewRequest("POST", "https://www.linkedin.com/checkpoint/lg/login-submit", strings.NewReader(formData.Encode()))
	setBrowserNavHeaders(req)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://www.linkedin.com")
	req.Header.Set("Referer", loginPage)
	resp, err = client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("submitting credentials: %w", err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	finalURL := resp.Request.URL.String()
	logger.Debug("Login submit: HTTP %d, final URL %s, title %q", resp.StatusCode, finalURL, htmlTitle(body))

	if linkedInCookie(client.Jar, "li_at") != "" {
		return finishLinkedInSession(client)
	}

	if isCloudflareChallenge(resp, body) {
		return nil, errLoginFatal{"LinkedIn (Cloudflare) served a bot challenge on login submit (HTTP 403)"}
	}
	if strings.Contains(finalURL, "/checkpoint/challenge") || htmlTitle(body) == "Security Verification | LinkedIn" {
		return nil, errLoginChallenge{finalURL}
	}
	for _, m := range loginErrorRe.FindAllSubmatch(body, -1) {
		if msg := strings.TrimSpace(string(m[1])); msg != "" {
			return nil, errLoginFatal{"LinkedIn rejected the credentials: " + msg}
		}
	}
	return nil, fmt.Errorf("no li_at session cookie after login (HTTP %d, landed on %s, page title %q)", resp.StatusCode, finalURL, htmlTitle(body))
}

// linkedInCookieLogin builds a session from an existing li_at cookie.
func linkedInCookieLogin(liAt string) (*LinkedInSession, error) {
	client, err := newLinkedInClient()
	if err != nil {
		return nil, err
	}
	liAt = strings.Trim(strings.TrimPrefix(strings.TrimSpace(liAt), "li_at="), "\"")
	client.Jar.SetCookies(linkedInBaseURL, []*http.Cookie{{Name: "li_at", Value: liAt, Path: "/", Domain: ".www.linkedin.com", Secure: true}})

	// Load the feed to pick up JSESSIONID and confirm the cookie is valid.
	req, _ := http.NewRequest("GET", "https://www.linkedin.com/feed/", nil)
	setBrowserNavHeaders(req)
	req.Header.Set("Sec-Fetch-Site", "none")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("validating li_at cookie: %w", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	logger.Debug("Cookie login: HTTP %d, final URL %s", resp.StatusCode, resp.Request.URL)
	if isCloudflareChallenge(resp, body) {
		return nil, fmt.Errorf("LinkedIn (Cloudflare) served a bot challenge (HTTP 403) while validating the cookie")
	}
	if strings.Contains(resp.Request.URL.Path, "login") || strings.Contains(resp.Request.URL.Path, "authwall") || linkedInCookie(client.Jar, "li_at") == "" {
		return nil, fmt.Errorf("li_at cookie was rejected by LinkedIn (redirected to %s); grab a fresh one from your browser", resp.Request.URL)
	}
	return finishLinkedInSession(client)
}

func finishLinkedInSession(client *http.Client) (*LinkedInSession, error) {
	jsession := strings.Trim(linkedInCookie(client.Jar, "JSESSIONID"), "\"")
	if jsession == "" {
		return nil, errLoginFatal{"logged in but no JSESSIONID cookie was set, cannot build the Voyager CSRF token"}
	}
	logger.Info("LinkedIn login successful")
	return &LinkedInSession{Client: client, AjaxToken: jsession}, nil
}

// ---------------------------------------------------------------------------
// Voyager API access
// ---------------------------------------------------------------------------

const voyagerGraphQL = "https://www.linkedin.com/voyager/api/graphql?"

// errRateLimited is returned when LinkedIn keeps throttling after backoff.
type errRateLimited struct{ detail string }

func (e errRateLimited) Error() string { return "LinkedIn rate limit: " + e.detail }

// errSessionLost is returned when LinkedIn invalidates the session mid-run.
type errSessionLost struct{ where string }

func (e errSessionLost) Error() string {
	return "LinkedIn session was invalidated (" + e.where + "); re-run later or supply a fresh -cookie"
}

// voyagerGet performs an authenticated Voyager API GET. Throttling responses
// (HTTP 429/999 or Fuse-limit bodies) are retried with backoff and reported to
// the user; every other non-200 is returned as an error with a body snippet.
func voyagerGet(rawURL string) ([]byte, error) {
	backoffs := []time.Duration{30 * time.Second, 60 * time.Second, 120 * time.Second}
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequest("GET", rawURL, nil)
		if err != nil {
			return nil, fmt.Errorf("building request: %w", err)
		}
		setVoyagerHeaders(req, linkedinSession.AjaxToken)
		req.Header.Set("Referer", "https://www.linkedin.com/search/results/people/")

		resp, err := linkedinSession.Client.Do(req)
		if err != nil {
			return nil, err
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("reading response: %w", err)
		}

		if p := resp.Request.URL.Path; strings.Contains(p, "/login") || strings.Contains(p, "/authwall") || strings.Contains(p, "/checkpoint") {
			return nil, errSessionLost{"redirected to " + resp.Request.URL.String()}
		}
		if resp.StatusCode == http.StatusUnauthorized {
			return nil, errSessionLost{"HTTP 401 from the API"}
		}

		// Fuse limits are per-endpoint quotas that last a long time; report
		// them immediately so the caller can switch to another endpoint
		// instead of sleeping.
		if strings.Contains(string(body), "Fuse limit") {
			return nil, errRateLimited{"Fuse limit reached for this endpoint"}
		}
		if resp.StatusCode == http.StatusForbidden && strings.Contains(string(body), "can't be accessed") {
			return nil, errProfileInaccessible{"This profile can't be accessed"}
		}

		throttled := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == 999 ||
			strings.Contains(string(body), "RATE_LIMITED")
		if throttled {
			if attempt >= len(backoffs) {
				return nil, errRateLimited{fmt.Sprintf("HTTP %d persisted after %d backoffs", resp.StatusCode, attempt)}
			}
			wait := backoffs[attempt]
			logger.Info("LinkedIn is throttling requests (HTTP %d), backing off %s (%d/%d)", resp.StatusCode, wait, attempt+1, len(backoffs))
			time.Sleep(wait)
			continue
		}

		if resp.StatusCode != http.StatusOK {
			snippet := strings.TrimSpace(string(body))
			if len(snippet) > 200 {
				snippet = snippet[:200] + "..."
			}
			return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, snippet)
		}
		return body, nil
	}
}

// politeSleep waits roughly d with +/-25% jitter so request timing is not
// perfectly periodic.
func politeSleep(d time.Duration) {
	if d <= 0 {
		return
	}
	jitter := time.Duration(rand.Int63n(int64(d)/2+1)) - d/4
	time.Sleep(d + jitter)
}

// ---------------------------------------------------------------------------
// Company lookup
// ---------------------------------------------------------------------------

func companyIDSearch() (string, error) {
	name := strings.TrimSpace(company)
	if name == "" {
		return "", fmt.Errorf("no company name or company ID supplied (use -c or -id)")
	}
	logger.Info("Pulling Company ID for %s", name)
	query := "includeWebMetadata=true&variables=(start:0,origin:SWITCH_SEARCH_VERTICAL,query:(keywords:" + url.QueryEscape(name) +
		",flagshipSearchIntent:SEARCH_SRP,queryParameters:List((key:resultType,value:List(COMPANIES))),includeFiltersInResponse:false))&&queryId=voyagerSearchDashClusters.8456d8ebf04d20b152309b0c7cfabee2"

	body, err := voyagerGet(voyagerGraphQL + query)
	if err != nil {
		return "", fmt.Errorf("company search failed: %w", err)
	}
	var parsed struct {
		Included []struct {
			TrackingUrn     string                 `json:"trackingUrn"`
			Title           *struct{ Text string } `json:"title"`
			PrimarySubtitle *struct{ Text string } `json:"primarySubtitle"`
		} `json:"included"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("company search returned unparseable JSON: %w", err)
	}

	found := 0
	fmt.Println()
	for _, item := range parsed.Included {
		if item.Title == nil || !strings.HasPrefix(item.TrackingUrn, "urn:li:company:") {
			continue
		}
		id := strings.TrimPrefix(item.TrackingUrn, "urn:li:company:")
		label := item.Title.Text
		if item.PrimarySubtitle != nil && item.PrimarySubtitle.Text != "" {
			label += " (" + item.PrimarySubtitle.Text + ")"
		}
		dots := max(0, 70-len([]rune(label)))
		fmt.Printf("   %s %s: %s\n", label, strings.Repeat(".", dots), id)
		found++
	}
	if found == 0 {
		return "", fmt.Errorf("LinkedIn returned no companies matching %q", name)
	}

	fmt.Print("\n   Select company ID value: ")
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Scan()
	selected := strings.TrimSpace(scanner.Text())
	fmt.Println()
	if _, err := strconv.ParseUint(selected, 10, 64); err != nil {
		return "", fmt.Errorf("invalid company ID %q", selected)
	}
	return selected, nil
}

// resolveCompanyID makes sure the global companyid is set, prompting via the
// company search if needed. Both NameSpi and JobSpi share the result.
func resolveCompanyID() error {
	if companyid != "" && companyid != "None" {
		return nil
	}
	id, err := companyIDSearch()
	if err != nil {
		return err
	}
	companyid = id
	return nil
}

// ---------------------------------------------------------------------------
// Employee enumeration (shared by NameSpi and JobSpi)
// ---------------------------------------------------------------------------

type linkedInEmployee struct {
	Name      string // display name as shown on LinkedIn
	ProfileID string // fsd_profile ID, used by JobSpi
}

var (
	employeeCache      []linkedInEmployee
	employeeCacheReady bool
	fsdProfileRe       = regexp.MustCompile(`urn:li:fsd_profile:([A-Za-z0-9_-]+)`)
)

const (
	searchPageSize   = 10
	searchMaxResults = 1000 // LinkedIn will not page people search past 1000
)

func peopleSearchURL(start int) string {
	return voyagerGraphQL + "variables=(start:" + strconv.Itoa(start) +
		",origin:COMPANY_PAGE_CANNED_SEARCH,query:(flagshipSearchIntent:SEARCH_SRP,queryParameters:List((key:currentCompany,value:List(" + companyid +
		")),(key:resultType,value:List(PEOPLE))),includeFiltersInResponse:false))&&queryId=voyagerSearchDashClusters.c4f33252de52295107ac12f946d34b0d"
}

type peopleSearchPage struct {
	Data struct {
		Data struct {
			SearchDashClustersByAll *struct {
				Metadata struct {
					TotalResultCount int `json:"totalResultCount"`
				} `json:"metadata"`
			} `json:"searchDashClustersByAll"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	} `json:"data"`
	Included []struct {
		Type              string                 `json:"$type"`
		EntityUrn         string                 `json:"entityUrn"`
		Title             *struct{ Text string } `json:"title"`
		NavigationContext *struct {
			URL string `json:"url"`
		} `json:"navigationContext"`
	} `json:"included"`
}

func fetchPeoplePage(start int) (*peopleSearchPage, error) {
	body, err := voyagerGet(peopleSearchURL(start))
	if err != nil {
		return nil, err
	}
	var page peopleSearchPage
	if err := json.Unmarshal(body, &page); err != nil {
		return nil, fmt.Errorf("unparseable search JSON: %w", err)
	}
	if len(page.Data.Errors) > 0 {
		return nil, fmt.Errorf("search API error: %s", page.Data.Errors[0].Message)
	}
	return &page, nil
}

// enumerateEmployees pages through the company's people search once and caches
// the result so NameSpi and JobSpi do not repeat ~100 requests.
func enumerateEmployees() ([]linkedInEmployee, error) {
	if employeeCacheReady {
		return employeeCache, nil
	}
	if err := resolveCompanyID(); err != nil {
		return nil, err
	}

	first, err := fetchPeoplePage(0)
	if err != nil {
		return nil, fmt.Errorf("people search for company %s failed: %w", companyid, err)
	}
	total := 0
	if first.Data.Data.SearchDashClustersByAll != nil {
		total = first.Data.Data.SearchDashClustersByAll.Metadata.TotalResultCount
	}
	if total == 0 {
		return nil, fmt.Errorf("LinkedIn reports 0 employees for company ID %s (wrong ID, or the account is restricted from search)", companyid)
	}
	target := min(total, searchMaxResults)
	if total > searchMaxResults {
		logger.Info("LinkedIn reports %d employees; search only exposes the first %d", total, searchMaxResults)
	} else {
		logger.Info("LinkedIn reports %d employees", total)
	}

	seen := map[string]bool{}
	var hidden int
	addPage := func(p *peopleSearchPage) int {
		results := 0
		for _, item := range p.Included {
			if !strings.HasSuffix(item.Type, "EntityResultViewModel") || item.Title == nil {
				continue
			}
			results++
			name := strings.TrimSpace(item.Title.Text)
			m := fsdProfileRe.FindStringSubmatch(item.EntityUrn)
			if name == "" || strings.HasPrefix(name, "LinkedIn Member") || m == nil {
				hidden++
				continue
			}
			if seen[m[1]] {
				continue
			}
			seen[m[1]] = true
			employeeCache = append(employeeCache, linkedInEmployee{Name: name, ProfileID: m[1]})
		}
		return results
	}

	prog := startProgress("Enumerating employees", target)
	addPage(first)
	prog.Set(min(searchPageSize, target))

	consecutiveEmpty, consecutiveErr := 0, 0
	stopReason := ""
	for start := searchPageSize; start < target; start += searchPageSize {
		politeSleep(time.Duration(sleep) * time.Second)
		page, err := fetchPeoplePage(start)
		if err != nil {
			if _, ok := err.(errSessionLost); ok {
				prog.Done()
				return employeeCache, err
			}
			consecutiveErr++
			logger.Error("People search page at offset %d failed: %v", start, err)
			if consecutiveErr >= 3 {
				stopReason = fmt.Sprintf("3 consecutive search failures (last: %v)", err)
				break
			}
			continue
		}
		consecutiveErr = 0
		if addPage(page) == 0 {
			consecutiveEmpty++
			if consecutiveEmpty >= 2 {
				stopReason = fmt.Sprintf("LinkedIn stopped returning results at offset %d (search result cap or commercial-use limit on this account)", start)
				break
			}
		} else {
			consecutiveEmpty = 0
		}
		prog.Set(min(start+searchPageSize, target))
	}
	prog.Done()

	if stopReason != "" {
		logger.Error("Employee enumeration stopped early: %s", stopReason)
	}
	logger.Info("Enumerated %d employee profiles (%d hidden/out-of-network \"LinkedIn Member\" results skipped)", len(employeeCache), hidden)
	employeeCacheReady = true
	return employeeCache, nil
}

// ---------------------------------------------------------------------------
// NameSpi
// ---------------------------------------------------------------------------

var parenRe = regexp.MustCompile(`\([^)]*\)|\[[^\]]*\]`)

// cleanEmployeeName turns a LinkedIn display name ("Kelly Jo Grosser, CDR")
// into "Kelly Grosser". It returns "" for names that cannot yield a usable
// first and last name (e.g. "Jesse W.").
func cleanEmployeeName(display string) string {
	n := parenRe.ReplaceAllString(display, " ")
	if i := strings.Index(n, ","); i >= 0 {
		n = n[:i]
	}
	if i := strings.Index(n, " | "); i >= 0 {
		n = n[:i]
	}
	var parts []string
	for _, p := range strings.Fields(n) {
		p = strings.Trim(p, "-'\".")
		if p == "" {
			continue
		}
		parts = append(parts, p)
	}
	if len(parts) < 2 {
		return ""
	}
	first, last := parts[0], parts[len(parts)-1]
	if len([]rune(first)) < 2 || len([]rune(last)) < 2 {
		return ""
	}
	// Both parts must be letters/hyphens/apostrophes only, which drops emoji,
	// digits and other decorations people put in their display names.
	for _, s := range []string{first, last} {
		for _, r := range s {
			if !(isLetter(r) || r == '-' || r == '\'') {
				return ""
			}
		}
	}
	return titleCase(first) + " " + titleCase(last)
}

func isLetter(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r > 127 && strings.ToUpper(string(r)) != strings.ToLower(string(r)))
}

// titleCase upper-cases the first rune and lower-cases the rest (rune-safe).
func titleCase(s string) string {
	r := []rune(strings.ToLower(s))
	if len(r) == 0 {
		return s
	}
	r[0] = []rune(strings.ToUpper(string(r[0])))[0]
	return string(r)
}

func nameSpi() error {
	employees, err := enumerateEmployees()
	if err != nil && len(employees) == 0 {
		return err
	}
	if err != nil {
		logger.Error("Using partial results: %v", err)
	}
	skipped := 0
	for _, e := range employees {
		if n := cleanEmployeeName(e.Name); n != "" {
			linkedInNamesList = append(linkedInNamesList, n)
		} else {
			skipped++
			logger.Debug("NameSpi skipped unusable name %q", e.Name)
		}
	}
	if skipped > 0 {
		logger.Info("NameSpi skipped %d names without a usable first/last name (initials, single names)", skipped)
	}
	return nil
}
