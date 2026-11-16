package main

// -livelogin: open a real Firefox window (driven by geckodriver/Selenium, same
// approach as GoKnock's Teams token capture), let the user sign in to LinkedIn
// by hand (MFA, email PINs, captchas all handled by a human), then read the
// li_at session cookie straight out of the browser over WebDriver. WebDriver
// can read HttpOnly cookies, so no MitM proxy is needed.

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/tebeka/selenium"
	"github.com/tebeka/selenium/firefox"
)

const (
	geckoDriverVersion = "v0.36.0"
	liveLoginTimeout   = 5 * time.Minute
)

func findFirefox() string {
	if p, err := exec.LookPath("firefox"); err == nil {
		return p
	}
	var paths []string
	switch runtime.GOOS {
	case "windows":
		paths = []string{
			filepath.Join(os.Getenv("ProgramFiles"), "Mozilla Firefox", "firefox.exe"),
			filepath.Join(os.Getenv("ProgramFiles(x86)"), "Mozilla Firefox", "firefox.exe"),
			filepath.Join(os.Getenv("LOCALAPPDATA"), "Mozilla Firefox", "firefox.exe"),
		}
	case "darwin":
		paths = []string{"/Applications/Firefox.app/Contents/MacOS/firefox"}
	default:
		paths = []string{"/usr/bin/firefox", "/usr/bin/firefox-esr", "/snap/bin/firefox", "/usr/local/bin/firefox"}
	}
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func geckoDriverAsset() (string, error) {
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "windows/amd64":
		return "win64.zip", nil
	case "windows/arm64":
		return "win-aarch64.zip", nil
	case "windows/386":
		return "win32.zip", nil
	case "darwin/amd64":
		return "macos.tar.gz", nil
	case "darwin/arm64":
		return "macos-aarch64.tar.gz", nil
	case "linux/amd64":
		return "linux64.tar.gz", nil
	case "linux/arm64":
		return "linux-aarch64.tar.gz", nil
	case "linux/386":
		return "linux32.tar.gz", nil
	}
	return "", fmt.Errorf("no geckodriver build for %s/%s; install geckodriver and put it on PATH", runtime.GOOS, runtime.GOARCH)
}

// setupGeckoDriver returns a geckodriver path: PATH first, then a cached copy
// in the user cache dir, otherwise it downloads the release from GitHub.
func setupGeckoDriver() (string, error) {
	if p, err := exec.LookPath("geckodriver"); err == nil {
		logger.Debug("Using geckodriver from PATH: %s", p)
		return p, nil
	}
	name := "geckodriver"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	cacheRoot, err := os.UserCacheDir()
	if err != nil {
		cacheRoot = os.TempDir()
	}
	dir := filepath.Join(cacheRoot, "SpiSuite", "geckodriver-"+geckoDriverVersion)
	driverPath := filepath.Join(dir, name)
	if _, err := os.Stat(driverPath); err == nil {
		logger.Debug("Using cached geckodriver: %s", driverPath)
		return driverPath, nil
	}

	asset, err := geckoDriverAsset()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("creating %s: %w", dir, err)
	}
	dlURL := fmt.Sprintf("https://github.com/mozilla/geckodriver/releases/download/%s/geckodriver-%s-%s", geckoDriverVersion, geckoDriverVersion, asset)
	logger.Info("Downloading geckodriver %s ...", geckoDriverVersion)
	logger.Debug("geckodriver URL: %s", dlURL)

	client := &http.Client{Timeout: 2 * time.Minute}
	resp, err := client.Get(dlURL)
	if err != nil {
		return "", fmt.Errorf("downloading geckodriver: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("downloading geckodriver: HTTP %d from %s", resp.StatusCode, dlURL)
	}
	archive := filepath.Join(dir, "download")
	f, err := os.Create(archive)
	if err != nil {
		return "", fmt.Errorf("saving geckodriver download: %w", err)
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		return "", fmt.Errorf("saving geckodriver download: %w", err)
	}
	f.Close()
	defer os.Remove(archive)

	if strings.HasSuffix(asset, ".zip") {
		err = extractFromZip(archive, name, driverPath)
	} else {
		err = extractFromTarGz(archive, name, driverPath)
	}
	if err != nil {
		return "", fmt.Errorf("extracting geckodriver: %w", err)
	}
	if err := os.Chmod(driverPath, 0o755); err != nil {
		return "", fmt.Errorf("making geckodriver executable: %w", err)
	}
	logger.Info("geckodriver ready: %s", driverPath)
	return driverPath, nil
}

func writeExecutable(dst string, r io.Reader) error {
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, r); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func extractFromZip(src, name, dst string) error {
	zr, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, f := range zr.File {
		if filepath.Base(f.Name) != name {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		defer rc.Close()
		return writeExecutable(dst, rc)
	}
	return fmt.Errorf("%s not found in archive", name)
}

func extractFromTarGz(src, name, dst string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return fmt.Errorf("%s not found in archive", name)
		}
		if err != nil {
			return err
		}
		if h.Typeflag == tar.TypeReg && filepath.Base(h.Name) == name {
			return writeExecutable(dst, tr)
		}
	}
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// liveLoginCapture opens Firefox at the LinkedIn login page and waits for the
// user to finish signing in, returning the li_at cookie value.
func liveLoginCapture() (string, error) {
	firefoxPath := findFirefox()
	if firefoxPath == "" {
		return "", fmt.Errorf("Firefox not found; install Firefox (or put it on PATH) to use -livelogin")
	}
	logger.Debug("Using Firefox: %s", firefoxPath)

	driverPath, err := setupGeckoDriver()
	if err != nil {
		return "", err
	}

	port, err := freePort()
	if err != nil {
		return "", fmt.Errorf("finding a free port for geckodriver: %w", err)
	}
	var driverLog io.Writer = io.Discard
	if debugMode {
		driverLog = os.Stderr
	}
	service, err := selenium.NewGeckoDriverService(driverPath, port, selenium.Output(driverLog))
	if err != nil {
		return "", fmt.Errorf("starting geckodriver: %w", err)
	}
	defer service.Stop()

	caps := selenium.Capabilities{}
	caps.AddFirefox(firefox.Capabilities{
		Binary: firefoxPath,
		Args:   []string{"--new-instance", "--no-remote"},
	})
	var wd selenium.WebDriver
	for attempt := 1; attempt <= 3; attempt++ {
		wd, err = selenium.NewRemote(caps, fmt.Sprintf("http://127.0.0.1:%d", port))
		if err == nil {
			break
		}
		logger.Debug("WebDriver session attempt %d/3 failed: %v", attempt, err)
		time.Sleep(2 * time.Second)
	}
	if err != nil {
		return "", fmt.Errorf("starting Firefox via geckodriver: %w", err)
	}

	// Close the browser even if the user hits Ctrl+C while we wait.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sig)
	closed := false
	quit := func() {
		if !closed {
			closed = true
			wd.Quit()
		}
	}
	defer quit()

	if err := wd.Get("https://www.linkedin.com/login"); err != nil {
		return "", fmt.Errorf("opening LinkedIn login page in Firefox: %w", err)
	}
	logger.Info("Firefox opened. Sign in to LinkedIn in that window (MFA/PIN prompts are fine).")
	logger.Info("Waiting up to %s for the login to complete; the browser closes automatically once the session cookie is captured.", liveLoginTimeout)

	deadline := time.After(liveLoginTimeout)
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-sig:
			quit()
			service.Stop()
			logger.Error("Interrupted, browser closed")
			os.Exit(1)
		case <-deadline:
			return "", fmt.Errorf("timed out after %s waiting for LinkedIn login in the browser", liveLoginTimeout)
		case <-tick.C:
			cookies, err := wd.GetCookies()
			if err != nil {
				// Usually means the user closed the window.
				if _, herr := wd.CurrentWindowHandle(); herr != nil {
					closed = true
					return "", fmt.Errorf("browser was closed before the login completed")
				}
				logger.Debug("Reading browser cookies failed: %v", err)
				continue
			}
			for _, c := range cookies {
				if c.Name == "li_at" && len(strings.Trim(c.Value, "\"")) > 20 {
					logger.Info("Captured LinkedIn session cookie from the browser")
					return strings.Trim(c.Value, "\""), nil
				}
			}
		}
	}
}
