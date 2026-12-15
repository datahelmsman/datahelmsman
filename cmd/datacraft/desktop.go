package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/datahelmsman/datahelmsman/internal/auth"
)

const desktopEmail = "local@datacraft.local"

// desktopUser returns the single local account, creating it on first start.
// Its password is random and never shown; the start link signs it in.
func desktopUser(accounts *auth.Service) (string, error) {
	if admin, ok := accounts.FirstAdmin(); ok {
		return admin.ID, nil
	}
	user, err := accounts.Register(desktopEmail, randomHex(24))
	if err != nil {
		return "", fmt.Errorf("create the local user: %w", err)
	}
	return user.ID, nil
}

func randomHex(n int) string {
	buffer := make([]byte, n)
	if _, err := rand.Read(buffer); err != nil {
		panic(err) // crypto/rand failing is unrecoverable
	}
	return hex.EncodeToString(buffer)
}

// browserCandidates lists Chromium-based browsers, which can show a page as
// an app window without tabs or address bar.
func browserCandidates() []string {
	switch runtime.GOOS {
	case "windows":
		var paths []string
		for _, root := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles"), os.Getenv("LocalAppData")} {
			if root == "" {
				continue
			}
			paths = append(paths,
				filepath.Join(root, "Microsoft", "Edge", "Application", "msedge.exe"),
				filepath.Join(root, "Google", "Chrome", "Application", "chrome.exe"),
				filepath.Join(root, "BraveSoftware", "Brave-Browser", "Application", "brave.exe"))
		}
		return paths
	case "darwin":
		return []string{
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
		}
	default:
		return []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "microsoft-edge", "microsoft-edge-stable", "brave-browser", "brave"}
	}
}

// findBrowser returns the first installed app-capable browser.
func findBrowser() (string, bool) {
	for _, candidate := range browserCandidates() {
		if path, err := exec.LookPath(candidate); err == nil {
			return path, true
		}
	}
	return "", false
}

// openWindow shows url as an app window and returns a channel that closes
// when the window is closed. Without an app-capable browser it opens the
// default browser and the channel never closes (the user ends DataCraft with
// Ctrl+C).
func openWindow(ctx context.Context, url, profileDir string) (<-chan struct{}, error) {
	closed := make(chan struct{})
	if browser, ok := findBrowser(); ok {
		// A private profile makes this a separate browser process, so waiting
		// for it means waiting for our window only.
		cmd := exec.CommandContext(ctx, browser,
			"--app="+url, "--user-data-dir="+profileDir,
			"--no-first-run", "--no-default-browser-check", "--window-size=1500,950")
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		go func() {
			_ = cmd.Wait()
			close(closed)
		}()
		return closed, nil
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	return closed, cmd.Start()
}
