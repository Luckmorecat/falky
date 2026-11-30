package identity

import (
	"context"
	"regexp"
)

// Device is a short description of a browser, read from its User-Agent. Both
// fields are display text from an untrusted header; either may be empty.
type Device struct {
	Browser string
	OS      string
}

type userAgentKey struct{}

// WithUserAgent records the User-Agent of the request ctx serves, so sessions
// and voice connections created under ctx can later say which device they
// came from.
func WithUserAgent(ctx context.Context, ua string) context.Context {
	return context.WithValue(ctx, userAgentKey{}, signInUA(ua))
}

// UserAgent is the bounded User-Agent WithUserAgent recorded, or empty.
func UserAgent(ctx context.Context) string {
	ua, _ := ctx.Value(userAgentKey{}).(string)
	return ua
}

type pattern struct {
	re   *regexp.Regexp
	name string
}

// Order matters: Chromium derivatives also claim Chrome and Safari, and
// Chrome claims Safari.
var browsers = []pattern{
	{regexp.MustCompile(`\bEdg(e|A|iOS)?/`), "Edge"},
	{regexp.MustCompile(`\b(OPR|Opera|OPiOS)/`), "Opera"},
	{regexp.MustCompile(`\bSamsungBrowser/`), "Samsung Internet"},
	{regexp.MustCompile(`\bYaBrowser/`), "Yandex Browser"},
	{regexp.MustCompile(`\bVivaldi/`), "Vivaldi"},
	{regexp.MustCompile(`\b(Firefox|FxiOS)/`), "Firefox"},
	{regexp.MustCompile(`\b(Chrome|CriOS|Chromium)/`), "Chrome"},
	{regexp.MustCompile(`\bVersion/[\d.]+.*\bSafari/`), "Safari"},
	{regexp.MustCompile(`\bAppleWebKit/.*\bMobile/`), "Safari"},
}

var systems = []pattern{
	{regexp.MustCompile(`\biPad\b`), "iPad"},
	{regexp.MustCompile(`\b(iPhone|iPod)\b`), "iPhone"},
	{regexp.MustCompile(`\bAndroid\b`), "Android"},
	{regexp.MustCompile(`\bCrOS\b`), "ChromeOS"},
	{regexp.MustCompile(`\bWindows\b`), "Windows"},
	{regexp.MustCompile(`\bMac OS X\b|\bMacintosh\b`), "macOS"},
	{regexp.MustCompile(`\bLinux\b|\bX11\b`), "Linux"},
}

// iPadOS asks for desktop sites by default and reads as a Mac; only touch
// devices say Mobile there.
var desktopIPad = regexp.MustCompile(`\bMacintosh\b.*\bMobile/`)

// DescribeDevice names the browser and system ua claims, as far as it says.
func DescribeDevice(ua string) Device {
	var d Device
	for _, p := range browsers {
		if p.re.MatchString(ua) {
			d.Browser = p.name
			break
		}
	}
	if desktopIPad.MatchString(ua) {
		d.OS = "iPad"
		return d
	}
	for _, p := range systems {
		if p.re.MatchString(ua) {
			d.OS = p.name
			break
		}
	}
	return d
}
