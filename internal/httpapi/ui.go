package httpapi

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/TanSayHuan1999/modelgate/internal/gateway"
	"github.com/TanSayHuan1999/modelgate/internal/store"
)

// The admin UI is server-rendered in the house style of the other
// shelf apps (dark slate + teal, no JS framework). Login is the
// ADMIN_TOKEN; sessions are in-memory cookies. Costs shown here are
// ESTIMATES from the in-repo price table and are labelled as such.

const uiCSS = `
  :root { color-scheme: dark; }
  * { box-sizing: border-box; }
  body { margin: 0; font-family: system-ui, -apple-system, "Segoe UI", sans-serif;
         background: #0b1220; color: #e2e8f0; }
  header { max-width: 1100px; margin: 0 auto; padding: 26px 24px 4px;
           display: flex; align-items: baseline; gap: 18px; flex-wrap: wrap; }
  h1 { margin: 0; font-size: 26px; letter-spacing: -0.5px; }
  h1 .accent { color: #2dd4bf; }
  nav a { color: #94a3b8; text-decoration: none; margin-right: 14px; font-size: 14px; }
  nav a.active { color: #2dd4bf; }
  nav form { display: inline; }
  nav button.link { background: none; border: 0; color: #94a3b8; cursor: pointer;
                    font: inherit; font-size: 14px; padding: 0; }
  main { max-width: 1100px; margin: 0 auto; padding: 16px 24px 44px; }
  section { background: #111c30; border: 1px solid #1e293b; border-radius: 12px;
            padding: 18px; margin-bottom: 20px; }
  h2 { margin: 0 0 12px; font-size: 16px; color: #f1f5f9; }
  .cards { display: grid; grid-template-columns: repeat(auto-fit, minmax(170px, 1fr)); gap: 14px; }
  .card { background: #111c30; border: 1px solid #1e293b; border-radius: 12px; padding: 16px; }
  .card .num { font-size: 26px; font-weight: 700; color: #f1f5f9; }
  .card .lbl { color: #94a3b8; font-size: 13px; margin-top: 4px; }
  table { width: 100%; border-collapse: collapse; font-size: 14px; }
  th, td { text-align: left; padding: 7px 8px; border-bottom: 1px solid #1e293b; }
  th { color: #94a3b8; font-weight: 600; font-size: 12px; text-transform: uppercase; letter-spacing: .04em; }
  label { display: block; font-size: 13px; color: #94a3b8; margin: 10px 0 4px; }
  input[type=text], input[type=number], input[type=password], select {
    width: 100%; background: #0b1220; color: #e2e8f0; border: 1px solid #334155;
    border-radius: 8px; padding: 9px 10px; font: inherit; }
  .row { display: grid; grid-template-columns: repeat(auto-fit, minmax(160px, 1fr)); gap: 12px; }
  button { background: #2dd4bf; color: #04211c; border: 0; border-radius: 8px;
           padding: 9px 16px; font-weight: 600; cursor: pointer; margin-top: 12px; }
  button.danger { background: transparent; color: #f87171; border: 1px solid #7f1d1d;
                  padding: 3px 10px; margin: 0; font-size: 12px; }
  .notice { background: #134e4a; border: 1px solid #2dd4bf; color: #ccfbf1;
            border-radius: 8px; padding: 12px 14px; margin-bottom: 16px; word-break: break-all; }
  .error { background: #450a0a; border: 1px solid #7f1d1d; color: #fecaca;
           border-radius: 8px; padding: 12px 14px; margin-bottom: 16px; }
  .badge { display: inline-block; font-size: 11px; font-weight: 700; border-radius: 999px;
           padding: 2px 8px; margin-right: 4px; }
  .badge.fb { background: #451a03; color: #fbbf24; border: 1px solid #92400e; }
  .badge.cache { background: #04211c; color: #2dd4bf; border: 1px solid #134e4a; }
  .badge.est { background: #1e293b; color: #94a3b8; border: 1px solid #334155; }
  .badge.err { background: #450a0a; color: #f87171; border: 1px solid #7f1d1d; }
  .badge.ok { background: #052e16; color: #4ade80; border: 1px solid #14532d; }
  .muted { color: #94a3b8; font-size: 13px; }
  code { font-family: ui-monospace, Menlo, monospace; }
  .login-wrap { max-width: 420px; margin: 60px auto; }
`

type uiPage struct {
	Title   string
	Active  string
	Notice  string
	Error   string
	Content any
}

var uiFuncs = template.FuncMap{
	"money":  func(v float64) string { return fmt.Sprintf("$%.4f", v) },
	"money6": func(v float64) string { return fmt.Sprintf("$%.6f", v) },
	"time":   func(t time.Time) string { return t.Format("15:04:05") },
	"date":   func(t time.Time) string { return t.Format("2006-01-02 15:04") },
}

func (s *Server) renderUI(w http.ResponseWriter, page uiPage, contentTmpl string) {
	tmpl, err := template.New("page").Funcs(uiFuncs).Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}} — modelgate</title>
<style>` + uiCSS + `</style>
</head>
<body>
<header>
  <h1>model<span class="accent">gate</span></h1>
  <nav>
    <a href="/admin" {{if eq .Active "dashboard"}}class="active"{{end}}>Dashboard</a>
    <a href="/admin/keys" {{if eq .Active "keys"}}class="active"{{end}}>Keys</a>
    <a href="/admin/routes" {{if eq .Active "routes"}}class="active"{{end}}>Routes</a>
    <a href="/admin/logs" {{if eq .Active "logs"}}class="active"{{end}}>Request log</a>
    <form method="post" action="/admin/logout"><button class="link" type="submit">Log out</button></form>
  </nav>
</header>
<main>
{{if .Notice}}<div class="notice">{{.Notice}}</div>{{end}}
{{if .Error}}<div class="error">{{.Error}}</div>{{end}}
{{template "content" .Content}}
</main>
</body>
</html>`)
	if err != nil {
		http.Error(w, "template error", http.StatusInternalServerError)
		return
	}
	if _, err := tmpl.Parse(`{{define "content"}}` + contentTmpl + `{{end}}`); err != nil {
		http.Error(w, "template error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = tmpl.Execute(w, page)
}

// ---- sessions -----------------------------------------------------------

const sessionCookie = "mg_admin"

func (s *Server) newSession(w http.ResponseWriter) {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	id := hex.EncodeToString(b)
	s.sessionsMu.Lock()
	if s.sessions == nil {
		s.sessions = map[string]time.Time{}
	}
	s.sessions[id] = time.Now().Add(24 * time.Hour)
	s.sessionsMu.Unlock()
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: id, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 86400,
	})
}

func (s *Server) hasSession(r *http.Request) bool {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return false
	}
	s.sessionsMu.Lock()
	defer s.sessionsMu.Unlock()
	exp, ok := s.sessions[c.Value]
	if !ok || time.Now().After(exp) {
		return false
	}
	return true
}

func (s *Server) dropSession(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		s.sessionsMu.Lock()
		delete(s.sessions, c.Value)
		s.sessionsMu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1})
}

// uiAuth guards UI pages: disabled admin → 503; no session → login.
func (s *Server) uiAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.AdminToken == "" {
			http.Error(w, "admin is disabled (ADMIN_TOKEN not set)", http.StatusServiceUnavailable)
			return
		}
		if !s.hasSession(r) {
			http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
			return
		}
		next(w, r)
	}
}

func (s *Server) registerUI(mux *http.ServeMux) {
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, "/admin", http.StatusSeeOther)
	})
	mux.HandleFunc("GET /admin/login", s.handleLoginPage)
	mux.HandleFunc("POST /admin/login", s.handleLogin)
	mux.HandleFunc("POST /admin/logout", func(w http.ResponseWriter, r *http.Request) {
		s.dropSession(w, r)
		http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
	})
	mux.HandleFunc("GET /admin", s.uiAuth(s.handleDashboard))
	mux.HandleFunc("GET /admin/keys", s.uiAuth(s.handleKeysPage))
	mux.HandleFunc("POST /admin/keys", s.uiAuth(s.handleKeysCreate))
	mux.HandleFunc("POST /admin/keys/{id}/revoke", s.uiAuth(s.handleKeysRevoke))
	mux.HandleFunc("GET /admin/routes", s.uiAuth(s.handleRoutesPage))
	mux.HandleFunc("POST /admin/routes", s.uiAuth(s.handleRoutesSave))
	mux.HandleFunc("GET /admin/logs", s.uiAuth(s.handleLogsPage))
}

// ---- login ----------------------------------------------------------------

const loginTmpl = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Log in — modelgate</title>
<style>` + uiCSS + `</style>
</head>
<body>
<div class="login-wrap">
<section>
  <h1 style="margin-bottom:6px">model<span style="color:#2dd4bf">gate</span></h1>
  <p class="muted">Admin sign-in. Use the server's ADMIN_TOKEN.</p>
  {{if .}}<div class="error">{{.}}</div>{{end}}
  <form method="post" action="/admin/login">
    <label for="token">Admin token</label>
    <input type="password" id="token" name="token" autocomplete="off" autofocus>
    <button type="submit">Sign in</button>
  </form>
</section>
</div>
</body>
</html>`

func (s *Server) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	if s.AdminToken == "" {
		http.Error(w, "admin is disabled (ADMIN_TOKEN not set)", http.StatusServiceUnavailable)
		return
	}
	if s.hasSession(r) {
		http.Redirect(w, r, "/admin", http.StatusSeeOther)
		return
	}
	s.renderLogin(w, "")
}

func (s *Server) renderLogin(w http.ResponseWriter, errMsg string) {
	tmpl := template.Must(template.New("login").Parse(loginTmpl))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = tmpl.Execute(w, errMsg)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if s.AdminToken == "" {
		http.Error(w, "admin is disabled (ADMIN_TOKEN not set)", http.StatusServiceUnavailable)
		return
	}
	if err := r.ParseForm(); err != nil {
		s.renderLogin(w, "Bad form submission.")
		return
	}
	got := r.FormValue("token")
	if subtle.ConstantTimeCompare([]byte(got), []byte(s.AdminToken)) != 1 {
		s.renderLogin(w, "That token doesn't match.")
		return
	}
	s.newSession(w)
	http.Redirect(w, r, "/admin", http.StatusSeeOther)
}

// ---- dashboard ---------------------------------------------------------------

type dashboardData struct {
	Dash      *store.Dashboard
	ErrorRate string
}

const dashboardTmpl = `
<div class="cards">
  <div class="card"><div class="num">{{.Dash.RequestsToday}}</div><div class="lbl">Requests today</div></div>
  <div class="card"><div class="num">{{.Dash.TokensToday}}</div><div class="lbl">Tokens today</div></div>
  <div class="card"><div class="num">{{money .Dash.EstSpendToday}}</div><div class="lbl">Est. spend today</div></div>
  <div class="card"><div class="num">{{.Dash.ErrorsToday}} ({{.ErrorRate}})</div><div class="lbl">Errors today</div></div>
  <div class="card"><div class="num">{{.Dash.CacheHitsToday}}</div><div class="lbl">Cache hits today</div></div>
</div>
<p class="muted">Spend figures are <strong>estimates</strong> from the in-repo price table — not billing data.</p>
<section>
  <h2>Spend by route (today)</h2>
  {{if .Dash.SpendByRoute}}
  <table><tr><th>Route</th><th>Requests</th><th>Tokens</th><th>Est. spend</th></tr>
  {{range .Dash.SpendByRoute}}<tr><td>{{.Name}}</td><td>{{.Requests}}</td><td>{{.Tokens}}</td><td>{{money .EstSpend}}</td></tr>{{end}}
  </table>
  {{else}}<p class="muted">No requests yet today.</p>{{end}}
</section>
<section>
  <h2>Spend by provider (today)</h2>
  {{if .Dash.SpendByProvider}}
  <table><tr><th>Provider</th><th>Requests</th><th>Tokens</th><th>Est. spend</th></tr>
  {{range .Dash.SpendByProvider}}<tr><td>{{.Name}}</td><td>{{.Requests}}</td><td>{{.Tokens}}</td><td>{{money .EstSpend}}</td></tr>{{end}}
  </table>
  {{else}}<p class="muted">No requests yet today.</p>{{end}}
</section>`

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	d, err := s.Store.Dashboard(r.Context(), dayStart)
	if err != nil {
		http.Error(w, "dashboard failed", http.StatusInternalServerError)
		return
	}
	rate := "0%"
	if d.RequestsToday > 0 {
		rate = fmt.Sprintf("%.0f%%", 100*float64(d.ErrorsToday)/float64(d.RequestsToday))
	}
	s.renderUI(w, uiPage{Title: "Dashboard", Active: "dashboard",
		Content: dashboardData{Dash: d, ErrorRate: rate}}, dashboardTmpl)
}

// ---- keys ----------------------------------------------------------------------

type keysData struct {
	Keys   []store.APIKey
	NewKey string
}

const keysTmpl = `
{{if .NewKey}}
<div class="notice"><strong>Key created — copy it now, it will not be shown again:</strong><br><code>{{.NewKey}}</code></div>
{{end}}
<section>
  <h2>Create a key</h2>
  <form method="post" action="/admin/keys">
    <div class="row">
      <div><label for="name">Name</label><input type="text" id="name" name="name" required></div>
      <div><label for="rate">Rate limit (req/min, 0 = unlimited)</label><input type="number" id="rate" name="rate_limit_per_min" value="0" min="0"></div>
      <div><label for="budget">Monthly token budget (0 = unlimited)</label><input type="number" id="budget" name="monthly_token_budget" value="0" min="0"></div>
    </div>
    <button type="submit">Create key</button>
  </form>
</section>
<section>
  <h2>Keys</h2>
  {{if .Keys}}
  <table><tr><th>ID</th><th>Name</th><th>Rate/min</th><th>Monthly budget</th><th>Created</th><th>Status</th><th></th></tr>
  {{range .Keys}}
    <tr>
      <td>{{.ID}}</td><td>{{.Name}}</td><td>{{.RateLimitPerMin}}</td><td>{{.MonthlyTokenBudget}}</td>
      <td>{{date .CreatedAt}}</td>
      <td>{{if .RevokedAt}}<span class="badge err">revoked</span>{{else}}<span class="badge ok">active</span>{{end}}</td>
      <td>{{if not .RevokedAt}}<form method="post" action="/admin/keys/{{.ID}}/revoke"><button class="danger" type="submit">Revoke</button></form>{{end}}</td>
    </tr>
  {{end}}
  </table>
  {{else}}<p class="muted">No keys yet.</p>{{end}}
</section>`

func (s *Server) handleKeysPage(w http.ResponseWriter, r *http.Request) {
	keys, err := s.Store.ListKeys(r.Context())
	if err != nil {
		http.Error(w, "listing keys failed", http.StatusInternalServerError)
		return
	}
	s.renderUI(w, uiPage{Title: "Keys", Active: "keys", Content: keysData{Keys: keys}}, keysTmpl)
}

func (s *Server) handleKeysCreate(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		http.Error(w, "name is required", http.StatusBadRequest)
		return
	}
	rate, _ := strconv.Atoi(r.FormValue("rate_limit_per_min"))
	budget, _ := strconv.ParseInt(r.FormValue("monthly_token_budget"), 10, 64)
	plaintext, err := gateway.GenerateKey()
	if err != nil {
		http.Error(w, "key generation failed", http.StatusInternalServerError)
		return
	}
	k := &store.APIKey{Name: name, KeyHash: gateway.HashKey(plaintext),
		RateLimitPerMin: rate, MonthlyTokenBudget: budget}
	if err := s.Store.CreateKey(r.Context(), k); err != nil {
		http.Error(w, "storing key failed", http.StatusInternalServerError)
		return
	}
	keys, _ := s.Store.ListKeys(r.Context())
	s.renderUI(w, uiPage{Title: "Keys", Active: "keys",
		Content: keysData{Keys: keys, NewKey: plaintext}}, keysTmpl)
}

func (s *Server) handleKeysRevoke(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad key id", http.StatusBadRequest)
		return
	}
	_ = s.Store.RevokeKey(r.Context(), id)
	http.Redirect(w, r, "/admin/keys", http.StatusSeeOther)
}

// ---- routes ----------------------------------------------------------------------

type routesData struct {
	Routes []store.Route
}

const routesTmpl = `
<section>
  <h2>Add / edit a route</h2>
  <p class="muted">The request's <code>model</code> field names a route. A route maps to a
  provider + model, with an optional single fallback used when the primary fails with a
  retryable error (5xx / 429 / timeout). Cache is exact-match and per-route opt-in.</p>
  <form method="post" action="/admin/routes">
    <div class="row">
      <div><label for="rname">Route name</label><input type="text" id="rname" name="name" required placeholder="fast"></div>
      <div><label for="rprov">Provider</label>
        <select id="rprov" name="provider"><option value="gemini">gemini</option><option value="openai-compat">openai-compat</option></select></div>
      <div><label for="rmodel">Model</label><input type="text" id="rmodel" name="model" required placeholder="gemini-3.5-flash-lite"></div>
    </div>
    <div class="row">
      <div><label for="rfbprov">Fallback provider (blank = none)</label>
        <select id="rfbprov" name="fallback_provider"><option value="">— none —</option><option value="gemini">gemini</option><option value="openai-compat">openai-compat</option></select></div>
      <div><label for="rfbmodel">Fallback model</label><input type="text" id="rfbmodel" name="fallback_model"></div>
      <div><label for="rcache">Exact-match cache</label>
        <select id="rcache" name="cache_enabled"><option value="false">off</option><option value="true">on</option></select></div>
    </div>
    <button type="submit">Save route</button>
  </form>
</section>
<section>
  <h2>Routes</h2>
  {{if .Routes}}
  <table><tr><th>Name</th><th>Provider</th><th>Model</th><th>Fallback</th><th>Cache</th></tr>
  {{range .Routes}}
    <tr><td><code>{{.Name}}</code></td><td>{{.Provider}}</td><td>{{.Model}}</td>
    <td>{{if .FallbackProvider}}{{.FallbackProvider}} / {{.FallbackModel}}{{else}}<span class="muted">—</span>{{end}}</td>
    <td>{{if .CacheEnabled}}<span class="badge cache">on</span>{{else}}<span class="muted">off</span>{{end}}</td></tr>
  {{end}}
  </table>
  {{else}}<p class="muted">No routes defined.</p>{{end}}
</section>`

func (s *Server) handleRoutesPage(w http.ResponseWriter, r *http.Request) {
	routes, err := s.Store.ListRoutes(r.Context())
	if err != nil {
		http.Error(w, "listing routes failed", http.StatusInternalServerError)
		return
	}
	s.renderUI(w, uiPage{Title: "Routes", Active: "routes", Content: routesData{Routes: routes}}, routesTmpl)
}

func (s *Server) handleRoutesSave(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	rt := &store.Route{
		Name:             strings.TrimSpace(r.FormValue("name")),
		Provider:         r.FormValue("provider"),
		Model:            strings.TrimSpace(r.FormValue("model")),
		FallbackProvider: r.FormValue("fallback_provider"),
		FallbackModel:    strings.TrimSpace(r.FormValue("fallback_model")),
		CacheEnabled:     r.FormValue("cache_enabled") == "true",
	}
	if rt.Name == "" || rt.Model == "" || (rt.Provider != "gemini" && rt.Provider != "openai-compat") {
		http.Error(w, "route name, a known provider and a model are required", http.StatusBadRequest)
		return
	}
	if rt.FallbackProvider == "" {
		rt.FallbackModel = ""
	}
	if err := s.Store.UpsertRoute(r.Context(), rt); err != nil {
		http.Error(w, "saving route failed", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/admin/routes", http.StatusSeeOther)
}

// ---- request log -------------------------------------------------------------------

type logsData struct {
	Logs []store.LogEntry
}

const logsTmpl = `
<section>
  <h2>Latest 100 requests</h2>
  <p class="muted">Costs are estimates from the in-repo price table. A cache hit costs no
  upstream tokens, so its estimate is 0. <span class="badge est">est. usage</span> marks
  streams whose provider omitted usage — those tokens are a gateway-side estimate.</p>
  {{if .Logs}}
  <table><tr><th>Time</th><th>Key</th><th>Route</th><th>Provider / model</th><th>In</th><th>Out</th><th>Latency</th><th>Est. cost</th><th>Status</th></tr>
  {{range .Logs}}
    <tr>
      <td>{{time .CreatedAt}}</td><td>{{.APIKeyID}}</td><td>{{.Route}}</td>
      <td>{{.Provider}} / {{.Model}}</td>
      <td>{{.PromptTokens}}</td><td>{{.CompletionTokens}}</td><td>{{.LatencyMS}}ms</td>
      <td>{{money6 .EstimatedCostUSD}}</td>
      <td>
        {{if eq .Status "ok"}}<span class="badge ok">ok</span>{{else}}<span class="badge err">{{.Status}}</span>{{end}}
        {{if .FallbackUsed}}<span class="badge fb">fallback</span>{{end}}
        {{if .CacheHit}}<span class="badge cache">cache hit</span>{{end}}
        {{if .UsageEstimated}}<span class="badge est">est. usage</span>{{end}}
        {{if .Error}}<div class="muted">{{.Error}}</div>{{end}}
      </td>
    </tr>
  {{end}}
  </table>
  {{else}}<p class="muted">No requests logged yet.</p>{{end}}
</section>`

func (s *Server) handleLogsPage(w http.ResponseWriter, r *http.Request) {
	logs, err := s.Store.RecentLogs(r.Context(), 100)
	if err != nil {
		http.Error(w, "loading log failed", http.StatusInternalServerError)
		return
	}
	s.renderUI(w, uiPage{Title: "Request log", Active: "logs", Content: logsData{Logs: logs}}, logsTmpl)
}
