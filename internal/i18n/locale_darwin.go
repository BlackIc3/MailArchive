//go:build darwin

package i18n

import (
	"os"
	"os/exec"
	"strings"
)

// SystemLocale returns the first preferred language of the macOS user. GUI
// apps don't get LANG from the environment, so we ask `defaults`.
func SystemLocale() string {
	out, err := exec.Command("defaults", "read", "-g", "AppleLanguages").Output()
	if err == nil {
		// Output looks like: (\n    "de-DE",\n    "en-US"\n)
		for _, line := range strings.Split(string(out), "\n") {
			line = strings.Trim(strings.TrimSpace(line), `",()`)
			if line != "" {
				return line
			}
		}
	}
	if out, err := exec.Command("defaults", "read", "-g", "AppleLocale").Output(); err == nil {
		return strings.TrimSpace(string(out))
	}
	return os.Getenv("LANG")
}
