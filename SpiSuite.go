package main

import (
	"bufio"
	"crypto/tls"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/term"
	"gopkg.in/yaml.v2"
)

const (
	Version = "0.10.0"
	Banner  = "\n" +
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

// log prints a timestamped line. If a progress bar is on screen it is cleared
// first and redrawn underneath, so log lines never get mangled into the bar.
func (l *Logger) log(level, format string, args ...interface{}) {
	outputMu.Lock()
	defer outputMu.Unlock()
	timestamp := time.Now().Format("01-02-06 15:04")
	message := fmt.Sprintf(format, args...)
	if activeProgress != nil {
		fmt.Print("\r\033[K")
	}
	fmt.Printf("%s - %s - %s\n", timestamp, level, message)
	if activeProgress != nil {
		activeProgress.draw()
	}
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
	LinkedInCookie   string `yaml:"LinkedInCookie"`
	HunterIODomain   string `yaml:"HunterIODomain"`
	HunterIOKey      string `yaml:"HunterIOKey"`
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
	linkedinSession       *LinkedInSession
	outputMu              sync.Mutex
	activeProgress        *progressBar
)

// progressBar renders "label [=====>    ] cur/total (pct%)" on one line.
type progressBar struct {
	label          string
	current, total int
}

func startProgress(label string, total int) *progressBar {
	p := &progressBar{label: label, total: total}
	outputMu.Lock()
	activeProgress = p
	p.draw()
	outputMu.Unlock()
	return p
}

// draw must be called with outputMu held.
func (p *progressBar) draw() {
	const width = 40
	var frac float64
	if p.total > 0 {
		frac = float64(p.current) / float64(p.total)
	}
	filled := int(frac * width)
	bar := strings.Repeat("=", filled)
	if filled < width {
		bar += ">" + strings.Repeat(" ", width-filled-1)
	}
	fmt.Printf("\r\033[K   %s [%s] %d/%d (%.1f%%)", p.label, bar, p.current, p.total, frac*100)
}

func (p *progressBar) Set(current int) {
	outputMu.Lock()
	p.current = current
	p.draw()
	outputMu.Unlock()
}

func (p *progressBar) Done() {
	outputMu.Lock()
	if activeProgress == p {
		activeProgress = nil
		fmt.Println()
	}
	outputMu.Unlock()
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
	linkedin_cookie     string
	liveLogin           bool
	proxyAddr           string
)

func confirmAction(prompt string) bool {
	fmt.Print(prompt)
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Scan()
	input := strings.ToLower(strings.TrimSpace(scanner.Text()))
	return input == "y" || input == "yes" || input == ""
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
			mangledName = firstRune(firstPart) + "." + lastPart
		case 3:
			mangledName = firstPart + "." + firstRune(lastPart)
		case 4:
			mangledName = firstPart + lastPart
		case 5:
			mangledName = firstRune(firstPart) + lastPart
		case 6:
			mangledName = firstPart + firstRune(lastPart)
		case 7:
			mangledName = firstRune(lastPart) + firstPart
		case 8:
			mangledName = firstPart + "_" + lastPart
		case 9:
			mangledName = lastPart + "_" + firstPart
		case 10:
			mangledName = lastPart + "." + firstRune(firstPart)
		}

		mangledNamesList = append(mangledNamesList, strings.TrimSpace(mangledName))
		if printnames {
			mangledPrintNamesList = append(mangledPrintNamesList, strings.TrimSpace(name)+" : "+strings.TrimSpace(mangledName))
		}
	}
}

func firstRune(s string) string {
	for _, r := range s {
		return string(r)
	}
	return ""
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

func promptLine(prompt string) string {
	fmt.Print(prompt)
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Scan()
	return strings.TrimSpace(scanner.Text())
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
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
	flag.IntVar(&linkedInRetryAmount, "lir", 2, "Login attempts when LinkedIn presents a security checkpoint")
	flag.BoolVar(&jobspi, "js", false, "Run Job enumeration and output detailed employment information to CSV")
	flag.StringVar(&linkedin_cookie, "cookie", "", "LinkedIn li_at session cookie (skips username/password login)")
	flag.BoolVar(&liveLogin, "livelogin", false, "Sign in to LinkedIn in a Firefox window and capture the session cookie (needs Firefox; geckodriver is downloaded if missing)")
	flag.StringVar(&proxyAddr, "proxy", "", "HTTP proxy for LinkedIn traffic, e.g. http://127.0.0.1:8080 (defaults to HTTPS_PROXY env)")

	flag.Parse()

	logger = NewLogger(debugMode)

	if mangleOptions {
		showMangleOptions()
		os.Exit(0)
	}

	// Resolve settings: command-line flags win, then YAML, then prompt.
	cfg := loadYaml()
	if cfg == nil {
		cfg = &Config{}
	}
	pick := func(dst *string, yamlVal string) {
		if *dst == "" {
			*dst = strings.TrimSpace(yamlVal)
		}
	}
	useLinkedIn := linkedingen || jobspi
	if useLinkedIn {
		pick(&companyid, cfg.CompanyID)
		pick(&company, cfg.CompanyName)
		pick(&linkedin_cookie, cfg.LinkedInCookie)
		pick(&linkedin_username, cfg.LinkedInUsername)
		pick(&linkedin_password, cfg.LinkedInPassword)

		if companyid == "" && company == "" {
			company = promptLine("     Company Name: ")
		}
		if linkedin_cookie == "" && !liveLogin {
			if linkedin_username == "" {
				linkedin_username = promptLine("     LinkedIn Username: ")
			}
			if linkedin_password == "" {
				linkedin_password = getHiddenInput("     LinkedIn Password: ")
			}
		}
	}
	if hunterIO {
		pick(&hunterDomain, cfg.HunterIODomain)
		pick(&hunterApiKey, cfg.HunterIOKey)
		if hunterDomain == "" {
			hunterDomain = promptLine("     Hunter.io Domain to Query: ")
		}
		if hunterApiKey == "" {
			hunterApiKey = promptLine("     Hunter.io API Key: ")
		}
	}

	collectingNames := linkedingen || hunterIO || statlikely
	if !collectingNames && !jobspi {
		logger.Error("No collection module selected, choose at least one of -li, -js, -hio, -sl")
		os.Exit(1)
	}
	if collectingNames && outputfile == "" && !printnames {
		logger.Error("No output option selected, choose an output file (-o) or print to screen (-pn)...")
		os.Exit(1)
	}

	if outputfile != "" && collectingNames {
		if _, err := os.Stat(outputfile); err == nil {
			if !confirmAction("Output File exists, overwrite? [Y/n] ") {
				logger.Error("Not overwriting file, exiting...")
				os.Exit(1)
			}
		}
	}
	if jobspi {
		if p := jobSpiCSVPath(outputfile); fileExists(p) && !confirmAction("JobSpi CSV "+p+" exists, overwrite? [Y/n] ") {
			logger.Error("Not overwriting %s, exiting...", p)
			os.Exit(1)
		}
	}

	if useLinkedIn {
		var err error
		linkedinSession, err = LinkedInLogin()
		if err != nil {
			logger.Error("LinkedIn login failed: %v", err)
			os.Exit(1)
		}
		if err := resolveCompanyID(); err != nil {
			logger.Error("%v", err)
			os.Exit(1)
		}
	}

	if linkedingen {
		logger.Info("Pulling Company LinkedIn Employee Names")
		if err := nameSpi(); err != nil {
			logger.Error("NameSpi failed: %v", err)
		}
		logger.Info("Pulled %d LinkedIn Employees for NameSpi", len(linkedInNamesList))
	}

	if jobspi {
		rows, err := jobSpi()
		if err != nil {
			logger.Error("JobSpi failed: %v", err)
		} else if rows == 0 {
			logger.Error("JobSpi found no current positions")
		}
		if !collectingNames {
			if err != nil {
				os.Exit(1)
			}
			return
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
		finalPotentialName := strings.ToLower(removeDiacritics(strings.TrimSpace(name)))
		if finalPotentialName != "" && !uniqueNames[finalPotentialName] {
			uniqueNames[finalPotentialName] = true
			printNamesFullList = append(printNamesFullList, finalPotentialName)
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
