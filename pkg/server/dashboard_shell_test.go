package server

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The tests in this file read the text of the built-in dashboard. They do not run app.js and
// they do not show the page in a browser.

var pagesOfTheDashboard = []string{"overview", "hosts", "subnets", "settings"}

var placesOfTheDashboard = []string{"/status", "/explore", "/settings"}

// dashboardScripts returns the text of all script files of the dashboard.
func dashboardScripts(files map[string]string) string {
	var names []string
	for name := range files {
		if strings.HasSuffix(name, ".js") {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	var scripts strings.Builder
	for _, name := range names {
		scripts.WriteString(files[name])
	}
	return scripts.String()
}

// The main navigation has three places. Each link has a hash, and each page has a section.
func TestDashboardHasThreePlaces(t *testing.T) {
	html := dashboardFiles(t)["index.html"]
	nav := regexp.MustCompile(`(?s)<nav\b[^>]*>(.*?)</nav>`).FindStringSubmatch(html)
	if nav == nil {
		t.Fatal("index.html has no nav element")
	}
	var links []string
	for _, m := range regexp.MustCompile(`<a\b[^>]*\shref="#([^"]*)"`).FindAllStringSubmatch(nav[1], -1) {
		links = append(links, m[1])
	}
	if !slices.Equal(links, placesOfTheDashboard) {
		t.Errorf("expected the links %v, got %v", placesOfTheDashboard, links)
	}
	for _, page := range pagesOfTheDashboard {
		if !regexp.MustCompile(`<section\b[^>]*\sid="page-` + page + `"`).MatchString(html) {
			t.Errorf("index.html has no section page-%s", page)
		}
	}
}

// The scripts get their elements by ID. An ID that the page does not have gives null, and then
// a part of the dashboard does nothing or the script stops.
func TestDashboardScriptFindsItsElements(t *testing.T) {
	files := dashboardFiles(t)
	found := regexp.MustCompile(`getElementById\('([^']+)'\)`).FindAllStringSubmatch(dashboardScripts(files), -1)
	if len(found) < 50 {
		t.Fatalf("expected the elements of the scripts, found %d", len(found))
	}
	for _, m := range found {
		if n := strings.Count(files["index.html"], ` id="`+m[1]+`"`); n != 1 {
			t.Errorf("index.html has %d elements with the ID %s, the scripts need one", n, m[1])
		}
	}
}

// Status is a shape and a color. Each shape is a symbol in index.html.
func TestDashboardStatusShapesAndIcons(t *testing.T) {
	files := dashboardFiles(t)
	symbols := map[string]string{}
	for _, m := range regexp.MustCompile(`(?s)<symbol id="([^"]+)"[^>]*>(.*?)</symbol>`).FindAllStringSubmatch(files["index.html"], -1) {
		symbols[m[1]] = m[2]
	}
	shapes := map[string]string{}
	for _, id := range []string{"s-up", "s-down", "s-excl", "s-pend"} {
		shape, ok := symbols[id]
		if !ok {
			t.Errorf("index.html has no symbol %s", id)
			continue
		}
		if other, same := shapes[shape]; same {
			t.Errorf("%s and %s have the same shape", id, other)
		}
		shapes[shape] = id
	}
	used := regexp.MustCompile(`<use href="#([a-z]-[a-z]+)"`)
	for _, name := range []string{"index.html", "app.js", "search.js"} {
		for _, m := range used.FindAllStringSubmatch(files[name], -1) {
			if _, ok := symbols[m[1]]; !ok {
				t.Errorf("%s uses the symbol %s, and index.html does not have it", name, m[1])
			}
		}
	}
}

// The page draws a symbol in a tree of its own (<use>). A selector of style.css with a parent
// outside of the symbol does not reach its elements. Thus the cross of the "down" shape has its
// color in an attribute, and the color is a token that the element gets from its parent.
func TestDashboardDownShapeHasACross(t *testing.T) {
	files := dashboardFiles(t)
	m := regexp.MustCompile(`(?s)<symbol id="s-down"[^>]*>.*?<path\b([^>]*)>`).FindStringSubmatch(files["index.html"])
	if m == nil || !regexp.MustCompile(`\sstroke="var\(--[\w-]+\)"`).MatchString(m[1]) {
		t.Errorf("expected a path in s-down with the attribute stroke and a token, got %q", m)
	}
	if selector := regexp.MustCompile(`(?m)^[^{}/]*\s\.cross\b`).FindString(files["style.css"]); selector != "" {
		t.Errorf("style.css has a selector that does not reach into <use>: %q", selector)
	}
}

// The color tokens of the design: the light value and the dark value.
var colorTokens = map[string][2]string{
	"--bg":          {"#ffffff", "#14161a"},
	"--rail":        {"#f6f7f8", "#191c21"},
	"--sunken":      {"#f0f1f3", "#22262d"},
	"--hover":       {"#eef2f7", "#232a35"},
	"--line":        {"#e2e5e9", "#2c313a"},
	"--line-strong": {"#858d97", "#6b7480"},
	"--text":        {"#171a1e", "#e7e9ec"},
	"--text-2":      {"#444c56", "#bcc2ca"},
	"--text-3":      {"#5c6570", "#959da8"},
	"--accent":      {"#1d5bb8", "#82b0f4"},
	"--accent-ink":  {"#ffffff", "#0b1626"},
	"--accent-soft": {"#e3ecfa", "#1c2a40"},
	"--down":        {"#b3261e", "#ff8277"},
	"--ok":          {"#17713f", "#62c693"},
	"--warn":        {"#855400", "#e9b45a"},
	"--warn-soft":   {"#fbf1da", "#2d2414"},
	"--warn-fill":   {"#b87a0a", "#d79a2b"},
	"--cell-up":     {"#46966a", "#468a66"},
	"--cell-off":    {"#858d97", "#6b7480"},
}

// The three blocks of style.css with the color tokens.
var tokenBlocks = []struct {
	name    string
	dark    int
	pattern *regexp.Regexp
}{
	{"light", 0, regexp.MustCompile(`(?m)^:root \{([^}]*)\}`)},
	{"dark by the system", 1, regexp.MustCompile(`@media \(prefers-color-scheme: dark\) \{\s*:root:not\(\[data-theme="light"\]\) \{([^}]*)\}`)},
	{"dark by the user", 1, regexp.MustCompile(`(?m)^:root\[data-theme="dark"\] \{([^}]*)\}`)},
}

var declaration = regexp.MustCompile(`(--[\w-]+)\s*:\s*([^;]+);`)

func declarations(block string) map[string]string {
	values := map[string]string{}
	for _, m := range declaration.FindAllStringSubmatch(block, -1) {
		values[m[1]] = strings.TrimSpace(m[2])
	}
	return values
}

// The dashboard has a light and a dark theme. The theme follows the system, and the user can
// select one. Thus the dark values are two times in style.css.
func TestDashboardColorTokens(t *testing.T) {
	css := dashboardFiles(t)["style.css"]
	for _, block := range tokenBlocks {
		m := block.pattern.FindStringSubmatch(css)
		if m == nil {
			t.Errorf("style.css has no token block for the theme %q", block.name)
			continue
		}
		values := declarations(m[1])
		for token, want := range colorTokens {
			if values[token] != want[block.dark] {
				t.Errorf("%s: expected %s: %s, got %q", block.name, token, want[block.dark], values[token])
			}
		}
	}
}

// luminance is the relative luminance of WCAG 2 for a color as #rrggbb.
func luminance(t *testing.T, color string) float64 {
	t.Helper()
	n, err := strconv.ParseUint(strings.TrimPrefix(color, "#"), 16, 32)
	if err != nil || len(color) != 7 {
		t.Fatalf("not a color: %q", color)
	}
	var sum float64
	for i, weight := range []float64{0.2126, 0.7152, 0.0722} {
		c := float64((n>>(16-8*i))&0xff) / 255
		if c <= 0.04045 {
			c /= 12.92
		} else {
			c = math.Pow((c+0.055)/1.055, 2.4)
		}
		sum += weight * c
	}
	return sum
}

// Text has a contrast of at least 5.0:1, and shapes and control borders at least 3:1, in both
// themes. The test takes the values from style.css.
func TestDashboardContrast(t *testing.T) {
	css := dashboardFiles(t)["style.css"]
	for _, block := range tokenBlocks {
		m := block.pattern.FindStringSubmatch(css)
		if m == nil {
			t.Fatalf("style.css has no token block for the theme %q", block.name)
		}
		values := declarations(m[1])
		check := func(foreground, background string, minimum float64) {
			t.Helper()
			a, b := luminance(t, values[foreground]), luminance(t, values[background])
			if ratio := (max(a, b) + 0.05) / (min(a, b) + 0.05); ratio < minimum {
				t.Errorf("%s: %s on %s has %.2f:1, expected %.1f:1", block.name, foreground, background, ratio, minimum)
			}
		}
		for _, text := range []string{"--text", "--text-2", "--text-3", "--accent", "--down", "--ok", "--warn"} {
			check(text, "--bg", 5.0)
		}
		check("--accent-ink", "--accent", 5.0)
		check("--text", "--warn-soft", 5.0)
		check("--accent", "--warn-soft", 5.0)
		check("--text", "--accent-soft", 5.0)
		check("--text-2", "--sunken", 5.0)
		// The rail, and a result of the search that is selected
		for _, text := range []string{"--text", "--text-2", "--text-3", "--accent"} {
			check(text, "--rail", 5.0)
		}
		for _, text := range []string{"--text-2", "--text-3"} {
			check(text, "--accent-soft", 4.5)
		}
		check("--down", "--accent-soft", 4.5)
		for _, shape := range []string{"--line-strong", "--cell-up", "--cell-off", "--warn-fill", "--down", "--ok"} {
			check(shape, "--bg", 3.0)
		}
	}
}

// A color that is not a token does not change with the theme. Also, each token that a file uses
// must exist: CSS gives no error for a name that it does not know.
func TestDashboardUsesOnlyColorTokens(t *testing.T) {
	files := dashboardFiles(t)
	comments := regexp.MustCompile(`(?s)/\*.*?\*/`)
	css := comments.ReplaceAllString(files["style.css"], "")
	defined := declarations(css)
	for _, block := range tokenBlocks {
		css = block.pattern.ReplaceAllString(css, "")
	}
	// "&#039;" is not a color
	literal := regexp.MustCompile(`(?:^|[^&\w])(#(?:[0-9a-fA-F]{8}|[0-9a-fA-F]{6}|[0-9a-fA-F]{3,4})\b|(?:rgba?|hsla?)\()`)
	uses := regexp.MustCompile(`(?:var|cssColor)\(\s*'?(--[\w-]+)`)
	for name, content := range map[string]string{"style.css": css, "app.js": files["app.js"], "routes.js": files["routes.js"], "search.js": files["search.js"], "index.html": files["index.html"]} {
		for _, m := range literal.FindAllStringSubmatch(content, -1) {
			t.Errorf("%s has the color %s outside of the token blocks", name, m[1])
		}
		for _, m := range uses.FindAllStringSubmatch(content, -1) {
			if _, ok := defined[m[1]]; !ok {
				t.Errorf("%s uses %s, and style.css does not define it", name, m[1])
			}
		}
	}
}
