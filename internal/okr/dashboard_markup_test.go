package okr

import (
	"errors"
	"strings"
	"testing"
)

func TestDashboardRejectsResourceReferencesOutsideItsBundle(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"SVG XLink":         `<svg><image XLINK:HREF="https://fixture.invalid/image"></image></svg>`,
		"SVG href":          `<svg><use href="https://fixture.invalid/image#source"></use></svg>`,
		"poster":            `<video POSTER="https://fixture.invalid/image"></video>`,
		"ping":              `<a href="#section" PING="https://fixture.invalid/ping">Jump</a>`,
		"inline style":      `<main style="background:URL(https://fixture.invalid/image)"></main>`,
		"style element":     `<style>@IMPORT "https://fixture.invalid/style";</style>`,
		"CSS comments":      `<style>main { background: u/**/rl(https://fixture.invalid/image) }</style>`,
		"CSS escape":        `<style>main { background: \75 rl(https://fixture.invalid/image) }</style>`,
		"CSS import escape": `<style>@im\70 ort "https://fixture.invalid/style";</style>`,
		"SVG attribute":     `<svg><rect fill="url(https://fixture.invalid/style#fill)"></rect></svg>`,
		"CSS entity":        `<main style="background:&#117;rl(https://fixture.invalid/image)"></main>`,
	}
	for name, markup := range cases {
		t.Run(name, func(t *testing.T) {
			bundle := DashboardBundle{Entry: "dashboard/index.html", Assets: map[string]DashboardAsset{
				"dashboard/index.html": {Body: []byte(markup)},
			}}
			if _, err := bundle.Markup(); !errors.Is(err, ErrInvalid) {
				t.Fatalf("accepted resource reference: %v", err)
			}
		})
	}
}

func TestDashboardValidatesBundledCSSBeforeEmbedding(t *testing.T) {
	t.Parallel()
	const entry = "dashboard/index.html"
	const style = "dashboard/style.css"
	bundle := DashboardBundle{Entry: entry, Assets: map[string]DashboardAsset{
		entry:               {Body: []byte(`<link rel="stylesheet" href="style.css"><script src="page.js"></script><svg><use xlink:href="#shape"></use></svg><img src="data:image/png;base64,AA==">`)},
		style:               {MIMEType: "text/css", Body: []byte("/* url(example) */ main { color: var(--text-bright) }")},
		"dashboard/page.js": {MIMEType: "text/javascript", Body: []byte("window.okr.ready()")},
	}}
	markup, err := bundle.Markup()
	if err != nil || !strings.Contains(markup, "data:text/css;") || !strings.Contains(markup, "data:text/javascript;") ||
		!strings.Contains(markup, `xlink:href="#shape"`) || !strings.Contains(markup, "data:image/png;base64,AA==") {
		t.Fatal(markup, err)
	}
	for _, css := range []string{`@\69mport "https://fixture.invalid/style";`, `x{background:Url (https://fixture.invalid/image)}`} {
		bundle.Assets[style] = DashboardAsset{MIMEType: "text/css", Body: []byte(css)}
		if _, err = bundle.Markup(); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted bundled CSS reference: %v", err)
		}
	}
}
