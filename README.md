# SpiSuite - v0.10.0

### Please make sure to read the README before using SpiSuite. 

v0.10.0 - LinkedIn login and JobSpi rework
- Fixed LinkedIn login failing when run directly (but working through Burp). LinkedIn is now behind Cloudflare bot management, which serves a 403 "Just a moment..." challenge to Go's (and Python's) default TLS fingerprint. All LinkedIn traffic now uses a Chrome TLS ClientHello over HTTP/2 (uTLS) with matching Chrome headers.
- Login failures now say why (wrong credentials, security checkpoint, Cloudflare block, etc.) instead of silently retrying. Credential errors no longer burn retries.
- New `-cookie` option (or `LinkedInCookie` in YAML) to use an existing browser `li_at` session instead of username/password.
- New `-livelogin` option: opens a Firefox window (via geckodriver, downloaded automatically if not on PATH), you sign in to LinkedIn by hand (MFA/PIN/captcha all fine), and SpiSuite grabs the `li_at` session cookie from the browser and prints it so you can reuse it with `-cookie`. Requires Firefox.
- New `-proxy` option (also honors `HTTPS_PROXY`) to route LinkedIn traffic through Burp or another CONNECT proxy. The proxy must support HTTP/2.
- Rewrote JobSpi experience parsing to follow LinkedIn's actual response structure: correct company names for multi-role companies, real employment type (was hardcoded to Full-time), total company tenure, time in role, start/end dates.
- JobSpi CSV now includes Time in Role, Dates, and Profile URL columns and is written as it goes, so an interrupted or throttled run keeps what it collected.
- JobSpi now handles LinkedIn's per-account "Fuse limit" on the experience endpoint (it trips after roughly 30 profiles) by automatically switching to the legacy positionGroups endpoint, which is metered separately. That endpoint has no employment type, so rows collected after the switch show N/A there. If both endpoints are limited it cools down (5m, then 10m) and then stops cleanly with the CSV intact.
- Out-of-network profiles are counted as "inaccessible" instead of being mistaken for rate limiting (which caused needless 60 second pauses).
- NameSpi and JobSpi share a single employee enumeration pass (half the search requests when using `-li -js`).
- Real rate-limit handling (HTTP 429/999, Fuse limits) with visible backoff; HTTP and API errors are surfaced instead of being silently dropped.
- Better name cleanup (pronouns, emoji, taglines, non-ASCII names) and de-duplication after normalization.
- `-js` can be run on its own without `-o`/`-pn` (CSV defaults to `jobspi_output.csv`).
- Command-line flags now take precedence over YAML values.
- `-lir` now counts login attempts against a security checkpoint and defaults to 2 (was 5). Re-logging in repeatedly after a checkpoint does not bypass it and risks account restrictions.
- Added a Makefile (`make build`, `make test`).

v0.9 - QoL and Success fixes
- Implemented progress bars throughout for better tracking of current status in modules
- Fixed the Hunter.io scraping module, now outputs correctly ("First Last" if default mangle (mode 0) or the email value if any other mode)
- Fixed LinkedIn and JobSpi to use the same Company information, as well as the same login session, so that its not asking for things twice or creating too many login attempts.
- LinkedIn has some heavy rate limiting when going through the expierence enumeration. Its not something I have found a way around currently. So you'll only get back a select number of users job inforamtion from the JobSpi function...
- No longer providing release binaries... if you cant build it, dont use it...
- Other QoL fixes for speed and reliability.
- NOTE: If you run SpiSuite or any LinkedIn enumeration to often (like more than twice), you will get drastically reduced results. 


v0.4 - Initial Release in Go
- This is a combination of NameSpi and JobSpi in a single tool. 

This tool is designed to create a list of employees for a company of your choice. It pulls from LinkedIn and/or Hunter.io, as well as the options to include statistically likely names (250k) and then mangle the output. The inclusion of JobSpi now allows the script to include employee information from LinkedIn about the employees current job, job role, length at job, location, and full name.

- The LinkedIn functionality pulls employees from the company LinkedIn page based on your LinkedIn account's connections. The more connections the better the results.
- The Hunter.io functionality pulls employee names based on your subscription level. The free version only allows 10. This will also identify the email format if you plan on mangling names for password guessing.
- The statistically likely functionality pulls 250k stat likely names. CAUTION: Its a really long list...
- The script also cleans up the names, removes duplicates, removes accents, changes capitalization for uniformity, and can mangle the output to however you want (10 options built in)
- YAML files are supported, I recommend against putting your LinkedIn password in the YAML file, therefore if you leave that option blank, the script will ask you for it after you run it.
- There is a DEBUG mode to help with troubleshooting issues.
- The script needs to be ran from a system that has previously logged into the LinkedIn account via web browser. If LinkedIn throws a security checkpoint, log in from a browser on the same IP, or grab the `li_at` cookie from your browser and use `-cookie`.
- LinkedIn does throttle things, so any excessive login attempts may get you blocked from non-interactive login for 24 hours
- LinkedIn module can pull the CompanyID based on the CompanyName provided. It will supply a list of potential ID's to select from.
- You do not need to supply EVERY option in the command itself. If you supply any collection methods (-li, -hio) and nothing else, the script will ask for the information required to complete the function. This is also mentioned below in the **Scraping Options** header.


------------------------------------------------------------------------------------

### Installation:
```
make build
```
or `go build -o SpiSuite .`

### Project files
All `.go` files build into the single SpiSuite binary:
- `SpiSuite.go` - flags/config, output, Hunter.io, StatLikely, name mangling
- `linkedin.go` - LinkedIn login (password, cookie), company lookup, employee enumeration, NameSpi
- `jobspi.go` - JobSpi position lookups, endpoint fallback, CSV output
- `transport.go` - Chrome TLS/HTTP2 fingerprint used for all LinkedIn traffic (gets past Cloudflare)
- `livelogin.go` - `-livelogin` Firefox/geckodriver cookie capture
- `jobspi_test.go` - parser unit tests (`make test`), not part of the binary

------------------------------------------------------------------------------------
# Usage
```
./SpiSuite -h

.d88888b           oo .d88888b           oo   dP
88.    "'             88.    "'               88
`Y88888b. 88d888b. dP `Y88888b. dP    dP dP d8888P .d8888b.
      `8b 88'  `88 88       `8b 88    88 88   88   88ooood8
d8'   .8P 88.  .88 88 d8'   .8P 88.  .88 88   88   88.  ...
 Y88888P  88Y888P' dP  Y88888P  `88888P' dP   dP   `88888P'
          88
          dP       #Waffl3ss                  v0.10.0

  -c string
        Company to search for
  -cookie string
        LinkedIn li_at session cookie (skips username/password login)
  -debug
        Turn on debug mode for error output
  -hapi string
        Hunter.io API Key
  -hdom string
        Domain to query in Hunter.io
  -hio
        Pull Emails from Hunter.io
  -id string
        Company ID to search for
  -js
        Run Job enumeration and output detailed employment information to CSV
  -li
        Run the LinkedIn module
  -lir int
        Login attempts when LinkedIn presents a security checkpoint (default 2)
  -m int
        Mangle Mode (use '-mo' to list mangle options). Only works with an output file (-o)
  -mo
        List Mangle Mode Options
  -livelogin
        Sign in to LinkedIn in a Firefox window and capture the session cookie (needs Firefox; geckodriver is downloaded if missing)
  -o string
        Write output to file
  -pass string
        LinkedIn.com Authenticated Password
  -pn
        Print found names to screen
  -proxy string
        HTTP proxy for LinkedIn traffic, e.g. http://127.0.0.1:8080 (defaults to HTTPS_PROXY env)
  -s int
        Time to sleep between requests (default 5)
  -sl
        Use Statistically Likely Usernames in output (CAUTION: Creates a VERY long list)
  -t int
        HTTP Request timeout (default 5)
  -user string
        LinkedIn.com Authenticated Username
  -yaml string
        Use YAML input file with options
```
### Examples

```
./SpiSuite -o MyOutput -li
./SpiSuite -o MyOutput -li -hio -yaml Sample.yaml
./SpiSuite -o MyOutput -li -hio -pn
./SpiSuite -o MyOutput -li -hio
./SpiSuite -o MyOutput -li -hio -sl
./SpiSuite -o MyOutput -li -hio -sl -js
./SpiSuite -pn -li 
./SpiSuite -js -id 1234567 -yaml Sample.yaml
./SpiSuite -o MyOutput -li -js -cookie "AQEDA..."
./SpiSuite -o MyOutput -li -proxy http://127.0.0.1:8080
./SpiSuite -o MyOutput -li -js -livelogin -c "Target Company"
```

------------------------------------------------------------------------------------
# Mangle Modes

If you want something else, use mode 0 and mangle it yourself.  
Mangle Modes included:
```
     0 = <First> <LAST>    (Default)
     1 = <FIRST>.<LAST>
     2 = <F>.<LAST>
     3 = <FIRST>.<L>
     4 = <FIRST><LAST>
     5 = <F><LAST>
     6 = <FIRST><L>
     7 = <LAST><F>
     8 = <FIRST>_<LAST>
     9 = <LAST>_<FIRST>
     10 = <LAST>.<F>
```
