package session

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

const (
	chromeOnMac    = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36"
	firefoxOnWin   = "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:131.0) Gecko/20100101 Firefox/131.0"
	safariOnIPhone = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1"
)

func TestDescribeUserAgent(t *testing.T) {
	cases := []struct {
		name, agent, browser, os string
	}{
		{"Chrome on macOS", chromeOnMac, "Chrome", "MacOS"},
		{"Firefox on Windows", firefoxOnWin, "Firefox", "Windows"},
		{"Safari on iOS", safariOnIPhone, "Safari", "iOS"},
		{"Edge on Windows", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36 Edg/130.0.0.0", "Edge", "Windows"},
		{"Firefox on Linux", "Mozilla/5.0 (X11; Linux x86_64; rv:131.0) Gecko/20100101 Firefox/131.0", "Firefox", "Linux"},
		{"empty", "", "", ""},
		{"not a browser", "curl/8.10.1", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			browser, os := describeUserAgent(c.agent)

			assert.Equal(t, c.browser, browser)
			assert.Equal(t, c.os, os)
		})
	}
}
