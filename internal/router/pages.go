package router

import (
	"fmt"
	"html"
	"net/http"
)

const pageTemplate = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>%[1]s</title>
<style>
:root{color-scheme:light dark;--bg:#f6f7f7;--fg:#1d2327;--muted:#646970;--card:#fff;--code:#f0f0f1}
@media (prefers-color-scheme:dark){:root{--bg:#1d2327;--fg:#f0f0f1;--muted:#a7aaad;--card:#2c3338;--code:#1d2327}}
body{margin:0;min-height:100vh;display:grid;place-items:center;background:var(--bg);color:var(--fg);font:16px/1.5 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif}
main{max-width:34rem;margin:1rem;padding:2rem;background:var(--card);border-radius:12px;box-shadow:0 1px 3px rgba(0,0,0,.12)}
h1{margin:0 0 .5rem;font-size:1.35rem}p{margin:.5rem 0;color:var(--muted)}
code{background:var(--code);padding:.15rem .4rem;border-radius:4px;color:var(--fg)}
</style></head>
<body><main><h1>%[1]s</h1>%[2]s</main></body></html>
`

// writePage renders a small self-contained HTML status page. body is trusted HTML.
func writePage(w http.ResponseWriter, status int, title, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, pageTemplate, html.EscapeString(title), body)
}

func pageUnknownHost(w http.ResponseWriter) {
	writePage(w, http.StatusNotFound, "No site here",
		`<p>No wpf site is configured for this address.</p><p>Run <code>wpf list</code> to see your sites.</p>`)
}

func pageStopped(w http.ResponseWriter, name string) {
	n := html.EscapeString(name)
	writePage(w, http.StatusServiceUnavailable, "Site is stopped",
		fmt.Sprintf(`<p>The site <strong>%s</strong> is not running.</p><p>Start it with <code>wpf start %s</code>.</p>`, n, n))
}

func pagePHPDown(w http.ResponseWriter, name string) {
	n := html.EscapeString(name)
	writePage(w, http.StatusBadGateway, "PHP is not responding",
		fmt.Sprintf(`<p>PHP for <strong>%s</strong> did not answer the request.</p><p>Check <code>wpf logs %s --service php</code>, or restart with <code>wpf restart %s</code>.</p>`, n, n, n))
}

func pageForbidden(w http.ResponseWriter) {
	writePage(w, http.StatusForbidden, "Forbidden", `<p>Access to this path is not allowed.</p>`)
}

func pageNotFound(w http.ResponseWriter) {
	writePage(w, http.StatusNotFound, "Not found", `<p>The requested file does not exist.</p>`)
}
