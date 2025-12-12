package main

import (
	"bufio"
	"crypto/tls"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/term"
	"gopkg.in/yaml.v2"
)

const (
	UserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:109.0) Gecko/20100101 Firefox/114.0"
	Version   = "0.9"
	Banner    = "\n" +
		".d88888b           oo .d88888b           oo   dP            \n" +
		"88.    \"'             88.    \"'               88            \n" +
		"`Y88888b. 88d888b. dP `Y88888b. dP    dP dP d8888P .d8888b. \n" +
		"      `8b 88'  `88 88       `8b 88    88 88   88   88ooood8 \n" +
		"d8'   .8P 88.  .88 88 d8'   .8P 88.  .88 88   88   88.  ... \n" +
		" Y88888P  88Y888P' dP  Y88888P  `88888P' dP   dP   `88888P' \n" +
		"          88                                          \n" +
		"          dP       #Waffl3ss                  v" + Version + "\n" +
		"\n"
)

type Logger struct {
	debugMode bool
}

func NewLogger(debugMode bool) *Logger {
	return &Logger{debugMode: debugMode}
}

func (l *Logger) log(level, format string, args ...interface{}) {
	now := time.Now()
	timestamp := now.Format("01-02-06 15:04")
	message := fmt.Sprintf(format, args...)
	fmt.Printf("%s - %s - %s\n", timestamp, level, message)
}

func (l *Logger) Info(format string, args ...interface{}) {
	l.log("INFO", format, args...)
}

func (l *Logger) Error(format string, args ...interface{}) {
	l.log("ERROR", format, args...)
}

func (l *Logger) Debug(format string, args ...interface{}) {
	if l.debugMode {
		l.log("DEBUG", format, args...)
	}
}

type Config struct {
	CompanyName      string `yaml:"CompanyName"`
	CompanyID        string `yaml:"CompanyID"`
	LinkedInUsername string `yaml:"LinkedInUsername"`
	LinkedInPassword string `yaml:"LinkedInPassword"`
	HunterIODomain   string `yaml:"HunterIODomain"`
	HunterIOKey      string `yaml:"HunterIOKey"`
}

type Experience struct {
	Title          string `json:"title"`
	Company        string `json:"company"`
	Location       string `json:"location"`
	Duration       string `json:"duration"`
	EmploymentType string `json:"employment_type"`
}

type JobEmployee struct {
	FullName    string       `json:"full_name"`
	URN         string       `json:"urn"`
	Experiences []Experience `json:"experiences"`
}

type LinkedInSession struct {
	Client    *http.Client
	AjaxToken string
}

type HunterResponse struct {
	Data struct {
		Domain  string `json:"domain"`
		Pattern string `json:"pattern"`
		Emails  []struct {
			Value     string `json:"value"`
			FirstName string `json:"first_name"`
			LastName  string `json:"last_name"`
		} `json:"emails"`
	} `json:"data"`
}

type HunterAccount struct {
	PlanName string `json:"plan_name"`
	Requests struct {
		Credits struct {
			Available float64 `json:"available"`
			Used      float64 `json:"used"`
		} `json:"credits"`
	} `json:"requests"`
}

var (
	logger                *Logger
	linkedInNamesList     []string
	hunterNamesList       []string
	printNamesFullList    []string
	mangledNamesList      []string
	mangledPrintNamesList []string
	statlikelyNamesList   []string
	retrySecCheck         = 1
	retryLILogin          = 1
	linkedinSession       *LinkedInSession
	outputMu              sync.Mutex
)

func clearLine() {
	fmt.Print("\r\033[K")
}

func printProgressBar(current, total int) {
	width := 50
	var progress float64
	if total > 0 {
		progress = float64(current) / float64(total)
	}
	filled := int(progress * float64(width))

	bar := "["
	for i := 0; i < width; i++ {
		if i < filled {
			bar += "="
		} else if i == filled && filled < width {
			bar += ">"
		} else {
			bar += " "
		}
	}
	bar += fmt.Sprintf("] %d/%d (%.1f%%)", current, total, progress*100)

	fmt.Print("\r" + bar)
}

func finishProgressBar() {
	outputMu.Lock()
	defer outputMu.Unlock()
	clearLine()
	fmt.Println()
}

var (
	company             string
	companyid           string
	sleep               int
	timeout             int
	outputfile          string
	linkedingen         bool
	printnames          bool
	hunterIO            bool
	hunterApiKey        string
	hunterDomain        string
	linkedin_username   string
	linkedin_password   string
	mangleMode          int
	mangleOptions       bool
	useyamlfile         string
	statlikely          bool
	debugMode           bool
	linkedInRetryAmount int
	jobspi              bool
)

func confirmAction(prompt string) bool {
	fmt.Print(prompt)
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Scan()
	input := strings.ToLower(strings.TrimSpace(scanner.Text()))
	return input == "y" || input == "yes" || input == ""
}

func LinkedInLogin() *LinkedInSession {
	if retrySecCheck >= linkedInRetryAmount {
		logger.Error("LinkedIn Security Check Implemented, %d retries attemped and failed. Please use the README for more info.", linkedInRetryAmount)
		os.Exit(0)
	}

	if retryLILogin >= 6 {
		logger.Error("Attempted to login to LinkedIn 5 times with no success. Please use the README for more info.")
		os.Exit(0)
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		logger.Debug("Failed to create cookie jar: %v", err)
		return nil
	}

	transport := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		Proxy:           http.ProxyFromEnvironment,
	}

	client := &http.Client{
		Jar:       jar,
		Transport: transport,
		Timeout:   time.Duration(timeout) * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return nil
		},
	}

	session := &LinkedInSession{
		Client: client,
	}

	req, _ := http.NewRequest("GET", "https://www.linkedin.com/uas/login?trk=guest_homepage-basic_nav-header-signin", nil)
	req.Header.Set("User-Agent", UserAgent)
	resp, err := client.Do(req)
	if err != nil {
		logger.Debug("LinkedIn initial request error: %v", err)
		return nil
	}
	defer resp.Body.Close()

	var csrfCookie string
	loginURL, _ := url.Parse("https://www.linkedin.com/uas/login")
	cookies := jar.Cookies(loginURL)

	for _, cookie := range cookies {
		if cookie.Name == "bcookie" {
			parts := strings.Split(cookie.Value, "&")
			if len(parts) > 1 {
				csrfCookie = strings.Trim(parts[1], "\"")
			}
			if csrfCookie == "" {
				logger.Error("Failed to pull CSRF token")
				return nil
			}
			break
		}
	}

	formData := url.Values{
		"session_key":      {linkedin_username},
		"session_password": {linkedin_password},
		"isJsEnabled":      {"false"},
		"loginCsrfParam":   {csrfCookie},
	}

	req, _ = http.NewRequest("POST", "https://www.linkedin.com/checkpoint/lg/login-submit", strings.NewReader(formData.Encode()))
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err = client.Do(req)
	if err != nil {
		logger.Debug("LinkedIn login request error: %v", err)
		return nil
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	bodyStr := string(bodyBytes)

	if strings.Contains(resp.Request.URL.String(), "/checkpoint/challenge/") {
		retrySecCheck++
		logger.Debug("LinkedIn Challenge/Security Check detected - Bypass Attempt #%d", retrySecCheck)
		time.Sleep(5 * time.Second)
		return LinkedInLogin()
	}

	if strings.Contains(bodyStr, "<title>Security Verification | LinkedIn</title>") {
		retrySecCheck++
		logger.Debug("LinkedIn Security Check Bypass Attempt #%d", retrySecCheck)
		time.Sleep(5 * time.Second)
		return LinkedInLogin()
	}

	cookies = jar.Cookies(loginURL)
	liAtFound := false
	var ajaxcookie string

	for _, cookie := range cookies {
		if cookie.Name == "li_at" {
			liAtFound = true
		}
		if cookie.Name == "JSESSIONID" {
			ajaxcookie = cookie.Value
		}
	}

	if !liAtFound {
		logger.Debug("li_at cookie not found - checking response for error messages")
		if strings.Contains(bodyStr, "challenge") || strings.Contains(bodyStr, "verification") {
			retrySecCheck++
			logger.Debug("LinkedIn challenge detected, retrying #%d", retrySecCheck)
		} else {
			retryLILogin++
			logger.Debug("LinkedIn Login Unsuccessful... Retrying attempt #%d", retryLILogin)
		}
		time.Sleep(3 * time.Second)
		return LinkedInLogin()
	}

	logger.Debug("LinkedIn Login Successful")

	session.AjaxToken = ajaxcookie

	return session
}

func companyIDSearch() string {
	if linkedinSession == nil {
		logger.Error("LinkedIn session not initialized")
		return ""
	}

	logger.Info("Pulling Company ID for %s", strings.TrimSpace(company))
	encodedCompany := url.QueryEscape(strings.TrimSpace(company))
	query := "includeWebMetadata=true&variables=(start:0,origin:SWITCH_SEARCH_VERTICAL,query:(keywords:" + encodedCompany + ",flagshipSearchIntent:SEARCH_SRP,queryParameters:List((key:resultType,value:List(COMPANIES))),includeFiltersInResponse:false))&&queryId=voyagerSearchDashClusters.8456d8ebf04d20b152309b0c7cfabee2"

	req, _ := http.NewRequest("GET", "https://www.linkedin.com/voyager/api/graphql?"+query, nil)
	req.Header.Set("Host", "www.linkedin.com")
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept", "application/vnd.linkedin.normalized+json+2.1")
	req.Header.Set("x-restli-protocol-version", "2.0.0")
	req.Header.Set("Csrf-Token", linkedinSession.AjaxToken)

	resp, err := linkedinSession.Client.Do(req)
	if err != nil {
		logger.Debug("Company search error: %v", err)
		return ""
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)

	var jsonObject map[string]interface{}
	if err := json.Unmarshal(bodyBytes, &jsonObject); err != nil {
		logger.Debug("Failed to parse company search response (status %d): %v", resp.StatusCode, err)
		return ""
	}

	if included, ok := jsonObject["included"].([]interface{}); ok {
		fmt.Println()
		for _, item := range included {
			if companyObj, ok := item.(map[string]interface{}); ok {
				if trackingUrn, exists := companyObj["trackingUrn"].(string); exists {
					parts := strings.Split(trackingUrn, ":")
					if len(parts) >= 4 {
						id := parts[3]
						if title, titleExists := companyObj["title"].(map[string]interface{}); titleExists {
							if text, textExists := title["text"].(string); textExists {
								companyname := text
								dotCount := max(0, 55-len(companyname))
								fmt.Printf("   %s%s: %s\n", companyname, strings.Repeat(".", dotCount), id)
							}
						}
					}
				}
			}
		}
	}

	fmt.Print("\n   Select company ID value: ")
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Scan()
	selectedID := strings.TrimSpace(scanner.Text())
	fmt.Println()

	return selectedID
}

func nameSpi() {
	if linkedinSession == nil {
		logger.Error("LinkedIn session not initialized")
		return
	}

	// Use global companyid or get it from company search
	currentCompanyID := companyid
	if currentCompanyID == "" || currentCompanyID == "None" {
		currentCompanyID = companyIDSearch()
		// Store back to global so jobSpi can reuse it
		companyid = currentCompanyID
	}

	if currentCompanyID == "" {
		logger.Error("No company ID provided")
		return
	}

	employeeSearchQuery := "/voyager/api/graphql?variables=(start:0,origin:COMPANY_PAGE_CANNED_SEARCH,query:(flagshipSearchIntent:SEARCH_SRP,queryParameters:List((key:currentCompany,value:List(" + currentCompanyID + ")),(key:resultType,value:List(PEOPLE))),includeFiltersInResponse:false))&&queryId=voyagerSearchDashClusters.c4f33252de52295107ac12f946d34b0d"

	req, _ := http.NewRequest("GET", "https://www.linkedin.com"+employeeSearchQuery, nil)
	req.Header.Set("Host", "www.linkedin.com")
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept", "application/vnd.linkedin.normalized+json+2.1")
	req.Header.Set("x-restli-protocol-version", "2.0.0")
	req.Header.Set("Csrf-Token", linkedinSession.AjaxToken)

	resp, err := linkedinSession.Client.Do(req)
	if err != nil {
		logger.Debug("Employee search error: %v", err)
		return
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	var jsonUserListObject map[string]interface{}
	if err := json.Unmarshal(bodyBytes, &jsonUserListObject); err != nil {
		logger.Debug("Failed to parse employee search response: %v", err)
		return
	}

	// Get total count
	var count int
	if data, ok := jsonUserListObject["data"].(map[string]interface{}); ok {
		if innerData, ok := data["data"].(map[string]interface{}); ok {
			if searchDash, ok := innerData["searchDashClustersByAll"].(map[string]interface{}); ok {
				if metadata, ok := searchDash["metadata"].(map[string]interface{}); ok {
					if totalCount, ok := metadata["totalResultCount"].(float64); ok {
						count = int(totalCount)
					}
				}
			}
		}
	}

	// Determine progress bar total and messaging
	maxUsers := 1000
	if count >= maxUsers {
		logger.Info("Found %d potential users for NameSpi, querying the first %d", count, maxUsers)
	} else {
		logger.Info("Found %d potential users for NameSpi, querying all users", count)
	}

	// Page through results - limit to 1000 records (100 pages) due to LinkedIn limits
	totalPages := int(math.Ceil(float64(count) / 10.0))
	maxPages := min(totalPages, 100) // Stop at 1000 records (100 pages * 10 records per page)

	// Progress bar uses the actual number we'll query (min of count or 1000)
	progressTotal := min(count, maxUsers)

	// Print initial progress bar (newline first to ensure clean line)
	fmt.Println()
	outputMu.Lock()
	printProgressBar(0, progressTotal)
	outputMu.Unlock()

	for countNum := 0; countNum < maxPages; countNum++ {
		pageQuery := "/voyager/api/graphql?variables=(start:" + strconv.Itoa(countNum*10) + ",origin:COMPANY_PAGE_CANNED_SEARCH,query:(flagshipSearchIntent:SEARCH_SRP,queryParameters:List((key:currentCompany,value:List(" + currentCompanyID + ")),(key:resultType,value:List(PEOPLE))),includeFiltersInResponse:false))&&queryId=voyagerSearchDashClusters.c4f33252de52295107ac12f946d34b0d"

		req, _ := http.NewRequest("GET", "https://www.linkedin.com"+pageQuery, nil)
		req.Header.Set("Host", "www.linkedin.com")
		req.Header.Set("User-Agent", UserAgent)
		req.Header.Set("Accept", "application/vnd.linkedin.normalized+json+2.1")
		req.Header.Set("x-restli-protocol-version", "2.0.0")
		req.Header.Set("Csrf-Token", linkedinSession.AjaxToken)

		resp, err := linkedinSession.Client.Do(req)
		if err != nil {
			logger.Debug("LinkedIn user module exception: %v", err)
			continue
		}

		bodyBytes, _ := io.ReadAll(resp.Body)
		var jsonUserContent map[string]interface{}
		json.Unmarshal(bodyBytes, &jsonUserContent)

		if included, ok := jsonUserContent["included"].([]interface{}); ok {
			for _, person := range included {
				if personObj, ok := person.(map[string]interface{}); ok {
					if title, titleExists := personObj["title"].(map[string]interface{}); titleExists {
						if text, textExists := title["text"].(string); textExists {
							nameField := text
							var first_name, last_name string

							if strings.Contains(nameField, ",") {
								cleanNameField := strings.Split(nameField, ",")[0]
								parts := strings.Fields(cleanNameField)
								if len(parts) >= 2 {
									first_name = parts[0]
									last_name = parts[len(parts)-1]
								}
							} else {
								parts := strings.Fields(nameField)
								if len(parts) >= 2 {
									first_name = parts[0]
									last_name = parts[len(parts)-1]
								}
							}

							if len(first_name) > 1 && len(last_name) > 1 &&
								!strings.Contains(first_name, "LinkedIn") &&
								!strings.Contains(last_name, ".") &&
								!strings.Contains(first_name, ".") {

								full_name := strings.ToUpper(first_name[:1]) + strings.ToLower(first_name[1:]) + " " + strings.ToUpper(last_name[:1]) + strings.ToLower(last_name[1:])
								if !strings.HasPrefix(full_name, ".") {
									linkedInNamesList = append(linkedInNamesList, full_name)
								}
							}
						}
					}
				}
			}
		}

		resp.Body.Close()

		// Update progress bar after each page (10 users per page)
		currentProgress := min((countNum+1)*10, progressTotal)
		outputMu.Lock()
		printProgressBar(currentProgress, progressTotal)
		outputMu.Unlock()

		time.Sleep(time.Duration(sleep) * time.Second)
	}

	// Finish progress bar
	finishProgressBar()
}

func jobSpi() []JobEmployee {
	if linkedinSession == nil {
		logger.Error("LinkedIn session not initialized")
		return nil
	}

	var linkedinEmployeeList []string
	var employees []JobEmployee

	currentCompanyID := companyid
	if currentCompanyID == "" || currentCompanyID == "None" {
		currentCompanyID = companyIDSearch()
	}

	if currentCompanyID == "" {
		logger.Error("No company ID provided")
		return employees
	}

	employeeSearchQuery := "/voyager/api/graphql?variables=(start:0,origin:COMPANY_PAGE_CANNED_SEARCH,query:(flagshipSearchIntent:SEARCH_SRP,queryParameters:List((key:currentCompany,value:List(" + currentCompanyID + ")),(key:resultType,value:List(PEOPLE))),includeFiltersInResponse:false))&&queryId=voyagerSearchDashClusters.c4f33252de52295107ac12f946d34b0d"

	req, _ := http.NewRequest("GET", "https://www.linkedin.com"+employeeSearchQuery, nil)
	req.Header.Set("Host", "www.linkedin.com")
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept", "application/vnd.linkedin.normalized+json+2.1")
	req.Header.Set("x-restli-protocol-version", "2.0.0")
	req.Header.Set("Csrf-Token", linkedinSession.AjaxToken)

	resp, err := linkedinSession.Client.Do(req)
	if err != nil {
		logger.Debug("Employee search error: %v", err)
		return employees
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	var jsonUserListObject map[string]interface{}
	if err := json.Unmarshal(bodyBytes, &jsonUserListObject); err != nil {
		logger.Debug("Failed to parse employee search response: %v", err)
		return employees
	}

	var count int
	if data, ok := jsonUserListObject["data"].(map[string]interface{}); ok {
		if innerData, ok := data["data"].(map[string]interface{}); ok {
			if searchDash, ok := innerData["searchDashClustersByAll"].(map[string]interface{}); ok {
				if metadata, ok := searchDash["metadata"].(map[string]interface{}); ok {
					if totalCount, ok := metadata["totalResultCount"].(float64); ok {
						count = int(totalCount)
					}
				}
			}
		}
	}

	// Determine progress bar total and messaging
	maxUsers := 1000
	if count >= maxUsers {
		logger.Info("Found %d potential users for JobSpi, querying the first %d", count, maxUsers)
	} else {
		logger.Info("Found %d potential users for JobSpi, querying all users", count)
	}

	totalPages := int(math.Ceil(float64(count) / 10.0))
	maxPages := min(totalPages, 100)

	// Progress bar uses the actual number we'll query (min of count or 1000)
	progressTotal := min(count, maxUsers)

	// Print initial progress bar (newline first to ensure clean line)
	fmt.Println()
	outputMu.Lock()
	printProgressBar(0, progressTotal)
	outputMu.Unlock()

	for countNum := 0; countNum < maxPages; countNum++ {
		pageQuery := "/voyager/api/graphql?variables=(start:" + strconv.Itoa(countNum*10) + ",origin:COMPANY_PAGE_CANNED_SEARCH,query:(flagshipSearchIntent:SEARCH_SRP,queryParameters:List((key:currentCompany,value:List(" + currentCompanyID + ")),(key:resultType,value:List(PEOPLE))),includeFiltersInResponse:false))&&queryId=voyagerSearchDashClusters.c4f33252de52295107ac12f946d34b0d"

		req, _ := http.NewRequest("GET", "https://www.linkedin.com"+pageQuery, nil)
		req.Header.Set("Host", "www.linkedin.com")
		req.Header.Set("User-Agent", UserAgent)
		req.Header.Set("Accept", "application/vnd.linkedin.normalized+json+2.1")
		req.Header.Set("x-restli-protocol-version", "2.0.0")
		req.Header.Set("Csrf-Token", linkedinSession.AjaxToken)

		resp, err := linkedinSession.Client.Do(req)
		if err != nil {
			logger.Debug("LinkedIn user module exception: %v", err)
			continue
		}

		bodyBytes, _ := io.ReadAll(resp.Body)
		var jsonUserContent map[string]interface{}
		json.Unmarshal(bodyBytes, &jsonUserContent)

		if included, ok := jsonUserContent["included"].([]interface{}); ok {
			for _, person := range included {
				if personObj, ok := person.(map[string]interface{}); ok {
					if title, titleExists := personObj["title"].(map[string]interface{}); titleExists {
						if text, textExists := title["text"].(string); textExists {
							nameField := text
							if navContext, navExists := personObj["navigationContext"].(map[string]interface{}); navExists {
								if urlStr, urlExists := navContext["url"].(string); urlExists {
									if strings.Contains(urlStr, "%3A") {
										fsdurn := strings.Split(urlStr, "%3A")[len(strings.Split(urlStr, "%3A"))-1]
										if !strings.Contains(nameField, "LinkedIn") && len(strings.Fields(nameField)) >= 2 {
											linkedinEmployeeList = append(linkedinEmployeeList, fmt.Sprintf("%s,%s", nameField, fsdurn))
										}
									}
								}
							}
						}
					}
				}
			}
		}

		resp.Body.Close()

		// Update progress bar after each page (10 users per page)
		currentProgress := min((countNum+1)*10, progressTotal)
		outputMu.Lock()
		printProgressBar(currentProgress, progressTotal)
		outputMu.Unlock()

		time.Sleep(time.Duration(sleep/2) * time.Second)
	}

	// Finish progress bar
	finishProgressBar()

	logger.Info("JobSpi enumeration completed: %d employee profiles found", len(linkedinEmployeeList))
	logger.Info("JobSpi Parsing Employment Details...")

	// Tracking counters
	noExperienceData := 0
	noCurrentPosition := 0
	successCount := 0

	// Progress bar for employee parsing
	totalEmployees := len(linkedinEmployeeList)
	fmt.Println()
	outputMu.Lock()
	printProgressBar(0, totalEmployees)
	outputMu.Unlock()

	consecutiveEmpty := 0
	rateLimitPauses := 0

	for i, employee := range linkedinEmployeeList {
		parts := strings.Split(employee, ",")
		if len(parts) != 2 {
			continue
		}
		fullName := parts[0]
		fsdurn := parts[1]

		experienceURL := fmt.Sprintf("https://www.linkedin.com/voyager/api/graphql?includeWebMetadata=false&variables=(profileUrn:urn%%3Ali%%3Afsd_profile%%3A%s,sectionType:experience,locale:en_US)&queryId=voyagerIdentityDashProfileComponents.7f5e16224b53da3d4b722ed8f8f5fbf8", fsdurn)

		req, _ := http.NewRequest("GET", experienceURL, nil)
		req.Header.Set("Host", "www.linkedin.com")
		req.Header.Set("User-Agent", UserAgent)
		req.Header.Set("Accept", "application/vnd.linkedin.normalized+json+2.1")
		req.Header.Set("x-restli-protocol-version", "2.0.0")
		req.Header.Set("Csrf-Token", linkedinSession.AjaxToken)

		resp, err := linkedinSession.Client.Do(req)
		if err != nil {
			logger.Error("LinkedIn Employee Info Exception for %s: %v", fullName, err)
			continue
		}

		bodyBytes, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		var experienceData map[string]interface{}
		if err := json.Unmarshal(bodyBytes, &experienceData); err != nil {
			logger.Error("Failed to parse experience data for %s: %v", fullName, err)
			continue
		}

		// Check for rate limit / fuse error
		bodyStr := string(bodyBytes)
		isRateLimited := strings.Contains(bodyStr, "Fuse limit") || strings.Contains(bodyStr, "RATE_LIMITED") || len(bodyBytes) < 600

		experiences := parseLinkedInExperienceJSON(experienceData)

		if len(experiences) == 0 && isRateLimited {
			consecutiveEmpty++
			// If 10+ consecutive empty responses, we're definitely rate limited - pause once
			if consecutiveEmpty >= 10 && rateLimitPauses < 3 {
				rateLimitPauses++
				logger.Info("JobSpi Rate limit detected (%d consecutive empty), pausing 60 seconds...", consecutiveEmpty)
				time.Sleep(60 * time.Second)
				consecutiveEmpty = 0
			}
		} else if len(experiences) > 0 {
			consecutiveEmpty = 0 // Reset on success
		}

		companyDurations := extractCompanyDurations(experienceData)
		experiences = cleanExperiences(experiences)
		currentPositions := extractCurrentPositions(experiences)

		for _, exp := range currentPositions {
			if totalDuration, exists := companyDurations[exp.Company]; exists {
				exp.Duration = totalDuration
			}
		}

		if len(experiences) == 0 {
			noExperienceData++
		} else if len(currentPositions) == 0 {
			noCurrentPosition++
		} else {
			successCount++
			experiencesList := make([]Experience, len(currentPositions))
			for j, exp := range currentPositions {
				experiencesList[j] = *exp
			}

			emp := JobEmployee{
				FullName:    fullName,
				URN:         fsdurn,
				Experiences: experiencesList,
			}
			employees = append(employees, emp)
		}

		// Update progress bar
		outputMu.Lock()
		printProgressBar(i+1, totalEmployees)
		outputMu.Unlock()

		time.Sleep(time.Duration(sleep/2) * time.Second)
	}

	// Finish progress bar
	finishProgressBar()

	logger.Info("JobSpi Results: %d with current positions, %d no experience data, %d no current position found", successCount, noExperienceData, noCurrentPosition)

	return employees
}

func outputJobSpiCSV(employees []JobEmployee, baseOutputFile string) {
	if len(employees) == 0 {
		logger.Error("No employee data to output")
		return
	}

	csvFileName := baseOutputFile
	if csvFileName == "" {
		csvFileName = "jobspi_output"
	}

	if strings.HasSuffix(csvFileName, ".csv") {
		csvFileName = strings.TrimSuffix(csvFileName, ".csv")
	}
	csvFileName += "_jobspi.csv"

	file, err := os.Create(csvFileName)
	if err != nil {
		logger.Error("Failed to create CSV output file: %v", err)
		return
	}
	defer file.Close()

	file.WriteString("Full Name,Job Title,Current Company,Total Duration at Company,Employment Type,Location\n")

	for _, employee := range employees {
		for _, exp := range employee.Experiences {
			totalDurationAtCompany := calculateTotalCompanyDuration(employee, exp.Company)

			escapedName := strings.ReplaceAll(employee.FullName, "\"", "\"\"")
			escapedTitle := strings.ReplaceAll(exp.Title, "\"", "\"\"")
			escapedCompany := strings.ReplaceAll(exp.Company, "\"", "\"\"")
			escapedDuration := strings.ReplaceAll(totalDurationAtCompany, "\"", "\"\"")
			escapedEmploymentType := strings.ReplaceAll(exp.EmploymentType, "\"", "\"\"")
			escapedLocation := strings.ReplaceAll(exp.Location, "\"", "\"\"")

			csvLine := fmt.Sprintf("\"%s\",\"%s\",\"%s\",\"%s\",\"%s\",\"%s\"\n",
				escapedName, escapedTitle, escapedCompany, escapedDuration, escapedEmploymentType, escapedLocation)
			file.WriteString(csvLine)
		}
	}

	logger.Info("JobSpi CSV output written to %s", csvFileName)
}

func hunterLookup() {
	if hunterApiKey == "" || hunterDomain == "" {
		logger.Error("Hunter.io API key or domain not provided")
		return
	}

	client := &http.Client{
		Timeout: time.Duration(timeout) * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		},
	}

	// Get account information
	accountURL := fmt.Sprintf("https://api.hunter.io/v2/account?api_key=%s", hunterApiKey)
	accountHTTPResp, err := client.Get(accountURL)
	if err != nil {
		logger.Debug("Hunter module exception: %v", err)
		return
	}

	var accountResp struct {
		Data HunterAccount `json:"data"`
	}

	body, _ := io.ReadAll(accountHTTPResp.Body)
	accountHTTPResp.Body.Close()

	if err := json.Unmarshal(body, &accountResp); err != nil {
		logger.Debug("Hunter module exception: %v", err)
		return
	}

	hunterAvailableCredits := accountResp.Data.Requests.Credits.Available
	hunterUsedCredits := accountResp.Data.Requests.Credits.Used
	hunterRemainingCredits := int(hunterAvailableCredits - hunterUsedCredits)

	logger.Info("Hunter.io Credits Remaining: %d", hunterRemainingCredits)
	if !confirmAction("Continue? [Y/n] ") {
		logger.Error("Not pulling names from Hunter.io")
		return
	}

	searchURL := fmt.Sprintf("https://api.hunter.io/v2/domain-search?domain=%s&api_key=%s", hunterDomain, hunterApiKey)
	searchHTTPResp, err := client.Get(searchURL)
	if err != nil {
		logger.Debug("Hunter module exception: %v", err)
		return
	}

	var searchResp HunterResponse
	body, _ = io.ReadAll(searchHTTPResp.Body)
	searchHTTPResp.Body.Close()

	if err := json.Unmarshal(body, &searchResp); err != nil {
		logger.Debug("Hunter module JSON parse exception: %v", err)
		return
	}

	domainHunterPattern := searchResp.Data.Pattern
	if domainHunterPattern == "" {
		domainHunterPattern = "No pattern identified in Hunter.IO"
	}
	logger.Info("Hunter.io Email Pattern Identified: %s", domainHunterPattern)
	logger.Info("Hunter.io Plan: %s", accountResp.Data.PlanName)
	logger.Info("Hunter.io Running Enumeration...")

	hunterCount := 0
	for _, email := range searchResp.Data.Emails {
		if mangleMode == 0 {
			// Use FirstName/LastName
			firstName := email.FirstName
			lastName := email.LastName
			if firstName != "" && lastName != "" {
				finalName := strings.ToUpper(firstName[:1]) + strings.ToLower(firstName[1:]) + " " + strings.ToUpper(lastName[:1]) + strings.ToLower(lastName[1:])
				hunterNamesList = append(hunterNamesList, finalName)
				hunterCount++
			}
		} else {
			// Use email value without @domain.com portion - add directly to mangled list
			emailValue := email.Value
			if emailValue != "" && strings.Contains(emailValue, "@") {
				username := strings.Split(emailValue, "@")[0]
				mangledNamesList = append(mangledNamesList, username)
				hunterCount++
				if printnames {
					// For print names, show "FirstName LastName : username"
					firstName := email.FirstName
					lastName := email.LastName
					if firstName != "" && lastName != "" {
						fullName := firstName + " " + lastName
						mangledPrintNamesList = append(mangledPrintNamesList, fullName+" : "+username)
					} else {
						mangledPrintNamesList = append(mangledPrintNamesList, username+" : "+username)
					}
				}
			}
		}
	}
	logger.Info("Hunter.io Pulled %d Employees", hunterCount)
}

func statLikelyUsers() {
	client := &http.Client{
		Timeout: time.Duration(timeout) * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		},
	}

	resp, err := client.Get("https://github.com/insidetrust/statistically-likely-usernames/raw/master/john.smith.txt")
	if err != nil {
		logger.Debug("Stat Likely module exception: %v", err)
		return
	}
	defer resp.Body.Close()

	logger.Info("StatLikely Running Enumeration...")
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		line := scanner.Text()
		parts := strings.Split(line, ".")
		if len(parts) >= 2 {
			statlikelyFirstName := parts[0]
			statlikelyLastName := parts[1]
			statlikelyFullName := statlikelyFirstName + " " + statlikelyLastName
			statlikelyNamesList = append(statlikelyNamesList, statlikelyFullName)
		}
	}
	logger.Info("StatLikely Pulled %d Names", len(statlikelyNamesList))
}

func mangleUsers(mangleMode int, nameList []string) {
	for _, name := range nameList {
		parts := strings.Fields(name)
		if len(parts) < 2 {
			continue
		}

		firstPart := strings.TrimSpace(parts[0])
		lastPart := strings.TrimSpace(parts[1])
		var mangledName string

		switch mangleMode {
		case 0:
			mangledName = firstPart + " " + lastPart
		case 1:
			mangledName = firstPart + "." + lastPart
		case 2:
			mangledName = string(firstPart[0]) + "." + lastPart
		case 3:
			mangledName = firstPart + "." + string(lastPart[0])
		case 4:
			mangledName = firstPart + lastPart
		case 5:
			mangledName = string(firstPart[0]) + lastPart
		case 6:
			mangledName = firstPart + string(lastPart[0])
		case 7:
			mangledName = string(lastPart[0]) + firstPart
		case 8:
			mangledName = firstPart + "_" + lastPart
		case 9:
			mangledName = lastPart + "_" + firstPart
		case 10:
			mangledName = lastPart + "." + string(firstPart[0])
		}

		mangledNamesList = append(mangledNamesList, strings.TrimSpace(mangledName))
		if printnames {
			mangledPrintNamesList = append(mangledPrintNamesList, strings.TrimSpace(name)+" : "+strings.TrimSpace(mangledName))
		}
	}
}

func showMangleOptions() {
	fmt.Println("  Available Mangle Modes:")
	fmt.Println("    0 = <First> <LAST>    (Default)")
	fmt.Println("    1 = <FIRST>.<LAST>")
	fmt.Println("    2 = <F>.<LAST>")
	fmt.Println("    3 = <FIRST>.<L>")
	fmt.Println("    4 = <FIRST><LAST>")
	fmt.Println("    5 = <F><LAST>")
	fmt.Println("    6 = <FIRST><L>")
	fmt.Println("    7 = <LAST><F>")
	fmt.Println("    8 = <FIRST>_<LAST>")
	fmt.Println("    9 = <LAST>_<FIRST>")
	fmt.Println("    10 = <LAST>.<F>")
}

func loadYaml() *Config {
	if useyamlfile == "" {
		return nil
	}

	if _, err := os.Stat(useyamlfile); err != nil {
		logger.Error("YAML file does not exist, exiting....")
		os.Exit(1)
	}

	data, err := os.ReadFile(useyamlfile)
	if err != nil {
		logger.Error("Failed to read YAML file")
		os.Exit(1)
	}

	var yamlcontents Config
	if err := yaml.Unmarshal(data, &yamlcontents); err != nil {
		logger.Debug("YAML module exception: %v", err)
		logger.Error("YAML File Error... Exiting...")
		os.Exit(1)
	}

	return &yamlcontents
}

func removeDiacritics(s string) string {
	result := make([]rune, 0, len(s))
	for _, r := range s {
		if r < 127 {
			result = append(result, r)
		} else {
			switch r {
			case 'À', 'Á', 'Â', 'Ã', 'Ä', 'Å':
				result = append(result, 'A')
			case 'à', 'á', 'â', 'ã', 'ä', 'å':
				result = append(result, 'a')
			case 'È', 'É', 'Ê', 'Ë':
				result = append(result, 'E')
			case 'è', 'é', 'ê', 'ë':
				result = append(result, 'e')
			case 'Ì', 'Í', 'Î', 'Ï':
				result = append(result, 'I')
			case 'ì', 'í', 'î', 'ï':
				result = append(result, 'i')
			case 'Ò', 'Ó', 'Ô', 'Õ', 'Ö':
				result = append(result, 'O')
			case 'ò', 'ó', 'ô', 'õ', 'ö':
				result = append(result, 'o')
			case 'Ù', 'Ú', 'Û', 'Ü':
				result = append(result, 'U')
			case 'ù', 'ú', 'û', 'ü':
				result = append(result, 'u')
			case 'Ç':
				result = append(result, 'C')
			case 'ç':
				result = append(result, 'c')
			case 'Ñ':
				result = append(result, 'N')
			case 'ñ':
				result = append(result, 'n')
			default:
				result = append(result, r)
			}
		}
	}
	return string(result)
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func getStringFromMap(m map[string]interface{}, key string) string {
	if val, ok := m[key]; ok {
		if str, ok := val.(string); ok {
			return str
		}
	}
	return ""
}

func getMapFromMap(m map[string]interface{}, key string) map[string]interface{} {
	if val, ok := m[key]; ok {
		if mapVal, ok := val.(map[string]interface{}); ok {
			return mapVal
		}
	}
	return nil
}

func getSliceFromMap(m map[string]interface{}, key string) []interface{} {
	if val, ok := m[key]; ok {
		if sliceVal, ok := val.([]interface{}); ok {
			return sliceVal
		}
	}
	return nil
}

func getHiddenInput(prompt string) string {
	fmt.Print(prompt)
	bytePassword, err := term.ReadPassword(int(syscall.Stdin))
	if err != nil {
		return ""
	}
	fmt.Println()
	return string(bytePassword)
}

func isLikelyDuration(text string) bool {
	if text == "" {
		return false
	}
	textLower := strings.ToLower(text)

	timeWords := []string{"yrs", "mos", "year", "month", "present", " - "}
	for _, word := range timeWords {
		if strings.Contains(textLower, word) {
			return true
		}
	}

	if strings.Contains(text, "·") {
		employmentTypes := []string{"full-time", "part-time", "contract", "freelance", "internship", "temporary", "volunteer"}
		for _, empType := range employmentTypes {
			if strings.Contains(textLower, empType) {
				return false
			}
		}
		re := regexp.MustCompile(`\d+\s*(yr|mo|year|month)`)
		if re.MatchString(textLower) {
			return true
		}
	}

	return false
}

func isLikelyEmploymentType(text string) bool {
	if text == "" {
		return false
	}
	employmentTypes := []string{"full-time", "part-time", "contract", "freelance", "internship", "temporary", "volunteer"}
	textLower := strings.ToLower(strings.TrimSpace(text))

	for _, empType := range employmentTypes {
		if textLower == empType {
			return true
		}
	}
	return false
}

func findCompanyNameInJSON(entityComponent map[string]interface{}) string {
	if entityComponent == nil {
		return ""
	}

	if titleV2 := getMapFromMap(entityComponent, "titleV2"); titleV2 != nil {
		if textObj := getMapFromMap(titleV2, "text"); textObj != nil {
			titleText := strings.TrimSpace(getStringFromMap(textObj, "text"))
			if image := getMapFromMap(entityComponent, "image"); image != nil {
				accessibilityText := getStringFromMap(image, "accessibilityText")
				if accessibilityText != "" && strings.Contains(strings.ToLower(accessibilityText), " logo") {
					companyName := strings.TrimSpace(strings.ReplaceAll(accessibilityText, " logo", ""))
					if strings.ToLower(companyName) == strings.ToLower(titleText) {
						return companyName
					}
				}
			}
		}
	}

	if subtitle := getMapFromMap(entityComponent, "subtitle"); subtitle != nil {
		subtitleText := getStringFromMap(subtitle, "text")
		if subtitleText != "" && !isLikelyDuration(subtitleText) && !isLikelyEmploymentType(subtitleText) {
			return subtitleText
		}
	}

	if image := getMapFromMap(entityComponent, "image"); image != nil {
		accessibilityText := getStringFromMap(image, "accessibilityText")
		if accessibilityText != "" && strings.Contains(strings.ToLower(accessibilityText), " logo") {
			companyName := strings.TrimSpace(strings.ReplaceAll(accessibilityText, " logo", ""))
			if companyName != "" {
				return companyName
			}
		}
	}

	return ""
}

func findCompanyNameByURN(companyURN string, jsonData map[string]interface{}) string {
	if companyURN == "" || jsonData == nil {
		return ""
	}

	included := getSliceFromMap(jsonData, "included")
	if included == nil {
		return ""
	}

	for _, item := range included {
		itemMap, ok := item.(map[string]interface{})
		if !ok {
			continue
		}

		components := getMapFromMap(itemMap, "components")
		if components == nil {
			continue
		}

		elements := getSliceFromMap(components, "elements")
		if elements == nil {
			continue
		}

		for _, element := range elements {
			elementMap, ok := element.(map[string]interface{})
			if !ok {
				continue
			}

			elementComponents := getMapFromMap(elementMap, "components")
			if elementComponents == nil {
				continue
			}

			entityComponent := getMapFromMap(elementComponents, "entityComponent")
			if entityComponent == nil {
				continue
			}

			textActionTarget := getStringFromMap(entityComponent, "textActionTarget")
			if strings.Contains(textActionTarget, companyURN) || (textActionTarget != "" && strings.Contains(textActionTarget, "company/")) {
				companyIDParts := strings.Split(companyURN, ":")
				if len(companyIDParts) > 0 {
					companyID := companyIDParts[len(companyIDParts)-1]
					if strings.Contains(textActionTarget, companyID) {
						if titleV2 := getMapFromMap(entityComponent, "titleV2"); titleV2 != nil {
							if textObj := getMapFromMap(titleV2, "text"); textObj != nil {
								titleText := strings.TrimSpace(getStringFromMap(textObj, "text"))

								var subtitleText string
								if subtitle := getMapFromMap(entityComponent, "subtitle"); subtitle != nil {
									subtitleText = getStringFromMap(subtitle, "text")
								}

								if subtitleText != "" && isLikelyDuration(subtitleText) {
									return titleText
								}

								if subtitleText != "" && !isLikelyDuration(subtitleText) && !isLikelyEmploymentType(subtitleText) {
									return subtitleText
								}
							}
						}
					}
				}
			}
		}
	}

	return ""
}

func cleanExperiences(experiences []*Experience) []*Experience {
	var cleaned []*Experience
	seenCombinations := make(map[string]bool)

	for _, exp := range experiences {
		title := exp.Title
		company := exp.Company

		if title == company {
			continue
		}

		titleLower := strings.ToLower(title)
		patterns := []string{"full-time", "part-time", "·", "yrs", "mos"}
		skip := false
		for _, pattern := range patterns {
			if strings.Contains(titleLower, pattern) {
				skip = true
				break
			}
		}
		if skip {
			continue
		}

		key := fmt.Sprintf("%s_%s_%s", exp.Title, exp.Company, exp.Duration)

		if !seenCombinations[key] {
			seenCombinations[key] = true
			cleaned = append(cleaned, exp)
		}
	}

	return cleaned
}

func extractCompanyDurations(jsonData map[string]interface{}) map[string]string {
	companyDurations := make(map[string]string)

	included := getSliceFromMap(jsonData, "included")
	if included == nil {
		return companyDurations
	}

	for _, item := range included {
		itemMap, ok := item.(map[string]interface{})
		if !ok {
			continue
		}

		components := getMapFromMap(itemMap, "components")
		if components == nil {
			continue
		}

		elements := getSliceFromMap(components, "elements")
		if elements == nil {
			continue
		}

		for _, element := range elements {
			elementMap, ok := element.(map[string]interface{})
			if !ok {
				continue
			}

			elementComponents := getMapFromMap(elementMap, "components")
			if elementComponents == nil {
				continue
			}

			entityComponent := getMapFromMap(elementComponents, "entityComponent")
			if entityComponent == nil {
				continue
			}

			titleV2 := getMapFromMap(entityComponent, "titleV2")
			if titleV2 == nil {
				continue
			}

			textObj := getMapFromMap(titleV2, "text")
			if textObj == nil {
				continue
			}

			titleText := strings.TrimSpace(getStringFromMap(textObj, "text"))
			if titleText == "" {
				continue
			}

			var subtitleText string
			if subtitle := getMapFromMap(entityComponent, "subtitle"); subtitle != nil {
				subtitleText = getStringFromMap(subtitle, "text")
			}

			if subtitleText != "" && isLikelyDuration(subtitleText) {
				totalDuration := subtitleText
				if strings.Contains(totalDuration, "·") {
					parts := strings.Split(totalDuration, "·")
					if len(parts) > 1 {
						totalDuration = strings.TrimSpace(parts[len(parts)-1])
					}
				}
				companyDurations[titleText] = totalDuration
			}
		}
	}

	return companyDurations
}

func calculateCompanyDuration(experience *Experience) string {
	duration := experience.Duration
	if duration == "" || duration == "N/A" {
		return "N/A"
	}

	if strings.Contains(duration, "·") {
		parts := strings.Split(duration, "·")
		if len(parts) > 1 {
			durationPart := strings.TrimSpace(parts[len(parts)-1])
			return durationPart
		}
	}

	return duration
}

func calculateTotalCompanyDuration(employee JobEmployee, targetCompany string) string {
	var companyExperiences []Experience
	for _, exp := range employee.Experiences {
		if strings.EqualFold(exp.Company, targetCompany) {
			companyExperiences = append(companyExperiences, exp)
		}
	}

	if len(companyExperiences) == 0 {
		return "N/A"
	}

	longestDuration := "N/A"
	for _, exp := range companyExperiences {
		duration := calculateCompanyDuration(&exp)
		if duration != "N/A" && duration != "" {
			if strings.Contains(strings.ToLower(duration), "yr") {
				longestDuration = duration
				break
			} else if longestDuration == "N/A" {
				longestDuration = duration
			}
		}
	}

	return longestDuration
}

func extractExperienceFromEntityComponent(entityComponent map[string]interface{}, jsonData map[string]interface{}) *Experience {
	if entityComponent == nil {
		return nil
	}

	titleV2 := getMapFromMap(entityComponent, "titleV2")
	if titleV2 == nil {
		return nil
	}

	textObj := getMapFromMap(titleV2, "text")
	if textObj == nil {
		return nil
	}

	titleText := strings.TrimSpace(getStringFromMap(textObj, "text"))
	if titleText == "" {
		return nil
	}

	var subtitleText string
	if subtitle := getMapFromMap(entityComponent, "subtitle"); subtitle != nil {
		subtitleText = getStringFromMap(subtitle, "text")
	}

	var captionText string
	if caption := getMapFromMap(entityComponent, "caption"); caption != nil {
		captionText = getStringFromMap(caption, "text")
	}

	var companyName, jobTitle, duration string
	employmentType := "Full-time"

	if subtitleText != "" {
		if isLikelyDuration(subtitleText) {
			companyName = titleText
			duration = subtitleText
			return nil
		} else if isLikelyEmploymentType(subtitleText) {
			jobTitle = titleText
			employmentType = subtitleText
		} else {
			jobTitle = titleText
			companyName = subtitleText
		}
	} else {
		jobTitle = titleText
	}

	if jobTitle == "" {
		return nil
	}

	if duration == "" && captionText != "" {
		if isLikelyDuration(captionText) {
			duration = captionText
		}
	}

	if companyName == "" {
		var companyURN string
		if image := getMapFromMap(entityComponent, "image"); image != nil {
			if detailData := getMapFromMap(image, "detailData"); detailData != nil {
				companyURN = getStringFromMap(detailData, "*companyLogo")
			}
		}

		if companyURN != "" && jsonData != nil {
			companyName = findCompanyNameByURN(companyURN, jsonData)
		}

		if companyName == "" {
			url := getStringFromMap(entityComponent, "textActionTarget")
			if url != "" && strings.Contains(url, "linkedin.com/company/") {
				urlParts := strings.Split(url, "/company/")
				if len(urlParts) > 1 {
					companyID := strings.TrimSuffix(urlParts[1], "/")
					companyURN := fmt.Sprintf("urn:li:fsd_company:%s", companyID)
					if jsonData != nil {
						companyName = findCompanyNameByURN(companyURN, jsonData)
					}
				}
			}
		}

		if companyName == "" {
			url := getStringFromMap(entityComponent, "textActionTarget")
			if url != "" && strings.Contains(url, "linkedin.com/company/") {
				urlParts := strings.Split(url, "/company/")
				if len(urlParts) > 1 {
					companyID := strings.TrimSuffix(urlParts[1], "/")
					if included := getSliceFromMap(jsonData, "included"); included != nil {
						for _, item := range included {
							if itemMap, ok := item.(map[string]interface{}); ok {
								if components := getMapFromMap(itemMap, "components"); components != nil {
									if elements := getSliceFromMap(components, "elements"); elements != nil {
										for _, element := range elements {
											if elementMap, ok := element.(map[string]interface{}); ok {
												if elementComponents := getMapFromMap(elementMap, "components"); elementComponents != nil {
													if ec := getMapFromMap(elementComponents, "entityComponent"); ec != nil {
														if strings.Contains(getStringFromMap(ec, "textActionTarget"), companyID) {
															if tV2 := getMapFromMap(ec, "titleV2"); tV2 != nil {
																if tObj := getMapFromMap(tV2, "text"); tObj != nil {
																	tText := strings.TrimSpace(getStringFromMap(tObj, "text"))
																	var sText string
																	if subtitle := getMapFromMap(ec, "subtitle"); subtitle != nil {
																		sText = getStringFromMap(subtitle, "text")
																	}
																	if tText != "" && isLikelyDuration(sText) {
																		companyName = tText
																		goto found
																	}
																}
															}
														}
													}
												}
											}
										}
									}
								}
							}
						}
					found:
					}
				}
			}
		}
	}

	if companyName == "" {
		companyName = findCompanyNameInJSON(entityComponent)
	}

	var location string
	if metadata := getMapFromMap(entityComponent, "metadata"); metadata != nil {
		metadataText := getStringFromMap(metadata, "text")
		if metadataText != "" && len(metadataText) < 100 {
			location = metadataText
		}
	}

	if companyName == "" {
		companyName = "Unknown Company"
	}

	if companyName != "" && strings.Contains(companyName, "·") {
		companyName = strings.TrimSpace(strings.Split(companyName, "·")[0])
	}

	if location == "" {
		location = "N/A"
	}
	if duration == "" {
		duration = "N/A"
	}

	experience := &Experience{
		Title:          jobTitle,
		Company:        companyName,
		Location:       location,
		Duration:       duration,
		EmploymentType: employmentType,
	}

	return experience
}

func parseLinkedInExperienceJSON(jsonData map[string]interface{}) []*Experience {
	included := getSliceFromMap(jsonData, "included")
	if included == nil {
		return nil
	}

	var experiences []*Experience

	for _, item := range included {
		itemMap, ok := item.(map[string]interface{})
		if !ok {
			continue
		}

		components := getMapFromMap(itemMap, "components")
		if components == nil {
			continue
		}

		elements := getSliceFromMap(components, "elements")
		if elements == nil {
			continue
		}

		for _, element := range elements {
			elementMap, ok := element.(map[string]interface{})
			if !ok {
				continue
			}

			elementComponents := getMapFromMap(elementMap, "components")
			if elementComponents == nil {
				continue
			}

			entityComponent := getMapFromMap(elementComponents, "entityComponent")
			if entityComponent == nil {
				continue
			}

			experience := extractExperienceFromEntityComponent(entityComponent, jsonData)
			if experience != nil {
				experiences = append(experiences, experience)
			}
		}
	}

	return experiences
}

func extractCurrentPositions(experiences []*Experience) []*Experience {
	var currentPositions []*Experience

	for _, exp := range experiences {
		duration := exp.Duration
		if duration != "" && strings.Contains(strings.ToLower(duration), "present") {
			currentPositions = append(currentPositions, exp)
		}
	}

	return currentPositions
}

func main() {
	fmt.Print(Banner)

	flag.StringVar(&company, "c", "", "Company to search for")
	flag.StringVar(&companyid, "id", "", "Company ID to search for")
	flag.IntVar(&sleep, "s", 5, "Time to sleep between requests")
	flag.IntVar(&timeout, "t", 5, "HTTP Request timeout")
	flag.StringVar(&outputfile, "o", "", "Write output to file")
	flag.BoolVar(&linkedingen, "li", false, "Run the LinkedIn module")
	flag.BoolVar(&printnames, "pn", false, "Print found names to screen")
	flag.BoolVar(&hunterIO, "hio", false, "Pull Emails from Hunter.io")
	flag.StringVar(&hunterApiKey, "hapi", "", "Hunter.io API Key")
	flag.StringVar(&hunterDomain, "hdom", "", "Domain to query in Hunter.io")
	flag.StringVar(&linkedin_username, "user", "", "LinkedIn.com Authenticated Username")
	flag.StringVar(&linkedin_password, "pass", "", "LinkedIn.com Authenticated Password")
	flag.IntVar(&mangleMode, "m", 0, "Mangle Mode (use '-mo' to list mangle options). Only works with an output file (-o)")
	flag.BoolVar(&mangleOptions, "mo", false, "List Mangle Mode Options")
	flag.StringVar(&useyamlfile, "yaml", "", "Use YAML input file with options")
	flag.BoolVar(&statlikely, "sl", false, "Use Statistically Likely Usernames in output (CAUTION: Creates a VERY long list)")
	flag.BoolVar(&debugMode, "debug", false, "Turn on debug mode for error output")
	flag.IntVar(&linkedInRetryAmount, "lir", 5, "Amount of times to attempt the LinkedIn Security bypass")
	flag.BoolVar(&jobspi, "js", false, "Run Job enumeration and output detailed employment information to CSV")

	flag.Parse()

	logger = NewLogger(debugMode)

	if mangleOptions {
		showMangleOptions()
		os.Exit(0)
	}

	yamlcontents := loadYaml()
	if yamlcontents != nil {
		if linkedingen || jobspi {
			if yamlcontents.CompanyID == "" && yamlcontents.CompanyName != "" {
				company = yamlcontents.CompanyName
			} else if companyid == "" && company == "" && yamlcontents.CompanyID == "" && yamlcontents.CompanyName != "" {
				fmt.Print("Company Name: ")
				scanner := bufio.NewScanner(os.Stdin)
				scanner.Scan()
				company = scanner.Text()
			} else if yamlcontents.CompanyID != "" {
				companyid = yamlcontents.CompanyID
			}

			if yamlcontents.LinkedInUsername != "" {
				linkedin_username = yamlcontents.LinkedInUsername
			} else if linkedin_username == "" {
				fmt.Print("LinkedIn Username: ")
				scanner := bufio.NewScanner(os.Stdin)
				scanner.Scan()
				linkedin_username = scanner.Text()
			}

			if yamlcontents.LinkedInPassword != "" {
				linkedin_password = yamlcontents.LinkedInPassword
			} else if linkedin_password == "" {
				linkedin_password = getHiddenInput("LinkedIn Password: ")
			}
		}

		if hunterIO {
			if yamlcontents.HunterIODomain != "" {
				hunterDomain = yamlcontents.HunterIODomain
			} else if hunterDomain == "" {
				fmt.Print("Hunter.io Domain to Query: ")
				scanner := bufio.NewScanner(os.Stdin)
				scanner.Scan()
				hunterDomain = scanner.Text()
			}

			if yamlcontents.HunterIOKey != "" {
				hunterApiKey = yamlcontents.HunterIOKey
			} else if hunterApiKey == "" {
				fmt.Print("Hunter.io API Key: ")
				scanner := bufio.NewScanner(os.Stdin)
				scanner.Scan()
				hunterApiKey = scanner.Text()
			}
		}
	} else {
		if (linkedingen || jobspi) && companyid == "" && company == "" {
			fmt.Print("     Company Name: ")
			scanner := bufio.NewScanner(os.Stdin)
			scanner.Scan()
			company = scanner.Text()
		}
		if (linkedingen || jobspi) && linkedin_username == "" {
			fmt.Print("     LinkedIn Username: ")
			scanner := bufio.NewScanner(os.Stdin)
			scanner.Scan()
			linkedin_username = scanner.Text()
		}
		if (linkedingen || jobspi) && linkedin_password == "" {
			linkedin_password = getHiddenInput("     LinkedIn Password: ")
		}
		if hunterIO && hunterDomain == "" {
			fmt.Print("     Hunter.io Domain to Query: ")
			scanner := bufio.NewScanner(os.Stdin)
			scanner.Scan()
			hunterDomain = scanner.Text()
		}
		if hunterIO && hunterApiKey == "" {
			fmt.Print("     Hunter.io API Key: ")
			scanner := bufio.NewScanner(os.Stdin)
			scanner.Scan()
			hunterApiKey = scanner.Text()
		}
	}

	if outputfile == "" && !printnames {
		logger.Error("No output option select, choose an output file (-o) or print to screen (-pn)...")
		os.Exit(1)
	}

	if outputfile != "" {
		if _, err := os.Stat(outputfile); err == nil {
			if !confirmAction("Output File exists, overwrite? [Y/n] ") {
				logger.Error("Not overwriting file, exiting...")
				os.Exit(1)
			}
			os.Remove(outputfile)
		}
	}

	if linkedingen || jobspi {
		linkedinSession = LinkedInLogin()
		if linkedinSession == nil {
			logger.Error("Errors with LinkedIn login")
			os.Exit(1)
		}
	}

	if linkedingen {
		logger.Info("Pulling Company LinkedIn Employee Names")
		nameSpi()
		logger.Info("Pulled %d LinkedIn Employees for NameSpi", len(linkedInNamesList))
	}

	if jobspi {
		employees := jobSpi()
		if len(employees) > 0 {
			outputJobSpiCSV(employees, outputfile)
			logger.Info("JobSpi completed: %d employees with job details", len(employees))
		} else {
			logger.Error("No employee job data found")
		}
	}

	if hunterIO {
		logger.Info("Pulling emails from Hunter.io")
		hunterLookup()
	}

	if statlikely {
		logger.Info("StatLikely Option enabled, this will generate a VERY long list")
		if confirmAction("Continue? [Y/n] ") {
			statLikelyUsers()
		} else {
			logger.Error("Not pulling names from StatLikely")
		}
	}

	if len(linkedInNamesList) == 0 && len(hunterNamesList) == 0 && len(statlikelyNamesList) == 0 && len(mangledNamesList) == 0 {
		logger.Error("No names obtained, Exiting...")
		os.Exit(1)
	}

	printNamesModifierList := append(append(linkedInNamesList, hunterNamesList...), statlikelyNamesList...)

	uniqueNames := make(map[string]bool)
	for _, name := range printNamesModifierList {
		if !uniqueNames[name] {
			uniqueNames[name] = true
			finalPotentialName := removeDiacritics(strings.ToUpper(name[:1]) + strings.ToLower(name[1:]))
			printNamesFullList = append(printNamesFullList, strings.ToLower(finalPotentialName))
		}
	}

	mangleUsers(mangleMode, printNamesFullList)

	totalPotentialUsers := len(printNamesFullList)
	totalPotentialUsersMangled := len(mangledNamesList)

	if outputfile != "" {
		file, err := os.Create(outputfile)
		if err != nil {
			logger.Error("Failed to create output file: %v", err)
			os.Exit(1)
		}
		defer file.Close()

		if mangleMode == 0 {
			for _, name := range printNamesFullList {
				file.WriteString(name + "\n")
			}
		} else {
			for _, name := range mangledNamesList {
				file.WriteString(name + "\n")
			}
		}
	}

	if printnames {
		fmt.Println()
		if mangleMode == 0 {
			for _, name := range printNamesFullList {
				fmt.Println(name)
			}
		} else {
			for _, name := range mangledPrintNamesList {
				fmt.Println(name)
			}
		}
		fmt.Println()
	}

	if mangleMode == 0 {
		logger.Info("Found a total of %d potential usernames", totalPotentialUsers)
	} else {
		logger.Info("Found a total of %d potential usernames", totalPotentialUsersMangled)
	}
}
